package fetcher

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nlewo/comin/internal/broker"
	"github.com/nlewo/comin/internal/types"
	"github.com/nlewo/comin/pkg/protobuf"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type Niks3Fetcher struct {
	config        types.Niks3Fetcher
	isFetching    atomic.Bool
	mu            sync.RWMutex
	submitRemotes chan []string
	broker        *broker.Broker
	remotes       []*protobuf.Niks3Remote
}

func NewNiks3Fetcher(config types.Niks3Fetcher, broker *broker.Broker) *Niks3Fetcher {
	f := &Niks3Fetcher{
		config:        config,
		broker:        broker,
		submitRemotes: make(chan []string),
	}
	names := make([]string, 0, len(config.Remotes))
	for name := range config.Remotes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		remote := config.Remotes[name]
		f.remotes = append(f.remotes, &protobuf.Niks3Remote{
			Name: name,
			Url:  remote.URL,
		})
	}
	return f
}

func (f *Niks3Fetcher) IsFetching() bool {
	return f.isFetching.Load()
}

func (f *Niks3Fetcher) TriggerFetch(remotes []string) {
	f.submitRemotes <- remotes
}

func (f *Niks3Fetcher) GetState() *protobuf.Fetcher {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return &protobuf.Fetcher{
		IsFetching: wrapperspb.Bool(f.isFetching.Load()),
		Status: &protobuf.Fetcher_Niks3Status{
			Niks3Status: &protobuf.Niks3Status{
				Remotes: cloneNiks3Remotes(f.remotes),
			},
		},
	}
}

func fetchPinStorePath(route string) (string, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(route)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() // nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("niks3 pin GET %s returned status %d", route, resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	storePath := strings.TrimSpace(string(body))
	if !strings.HasPrefix(storePath, "/nix/store/") {
		return "", fmt.Errorf("niks3 pin body is not a store path: %q", storePath)
	}
	return storePath, nil
}

func (f *Niks3Fetcher) Start(ctx context.Context) {
	logrus.Info("fetcher niks3: starting")
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case submittedRemotes := <-f.submitRemotes:
				logrus.Debugf("niks3 fetcher: remotes submitted: %v", submittedRemotes)
				f.isFetching.Store(true)
				for _, remoteName := range submittedRemotes {
					remoteCfg, ok := f.config.Remotes[remoteName]
					if !ok {
						logrus.Errorf("niks3 fetcher: unknown remote %s", remoteName)
						continue
					}
					storePath, err := fetchPinStorePath(remoteCfg.URL)
					errMsg := ""
					if err != nil {
						logrus.Errorf("niks3 fetcher: failed to fetch remote %s: %v", remoteName, err)
						errMsg = err.Error()
					}

					f.mu.Lock()
					for _, r := range f.remotes {
						if r.Name != remoteName {
							continue
						}
						r.FetchErrorMsg = errMsg
						r.Fetched = wrapperspb.Bool(err == nil)
						r.FetchedAt = timestamppb.New(time.Now().UTC())
						r.Updated = wrapperspb.Bool(false)
						if err == nil {
							previous := ""
							if r.Pininfo != nil {
								previous = r.Pininfo.StorePath
							}
							updated := previous != storePath
							r.Updated = wrapperspb.Bool(updated)
							operation := remoteCfg.Operation
							if operation == "" {
								operation = types.OperationSwitch
							}
							r.Pininfo = &protobuf.PinInfo{
								Name:      remoteName,
								StorePath: storePath,
								Url:       remoteCfg.URL,
								Operation: operation,
							}
							if updated {
								logrus.Infof("niks3 fetcher: remote %s updated to %s", remoteName, storePath)
							}
						}
					}
					f.mu.Unlock()
				}
				f.isFetching.Store(false)
				f.mu.RLock()
				status := &protobuf.Niks3Status{Remotes: cloneNiks3Remotes(f.remotes)}
				f.mu.RUnlock()
				f.broker.Publish(&protobuf.Event{
					Type: &protobuf.Event_Fetched_{
						Fetched: &protobuf.Event_Fetched{
							Type: &protobuf.Event_Fetched_Niks3Status{
								Niks3Status: status,
							},
							Verified: true,
						},
					},
					CreatedAt: timestamppb.New(time.Now().UTC()),
				})
			}
		}
	}()
}

// SortUpdatedNiks3Remotes returns updated remotes ordered switch-then-test, then by name.
func SortUpdatedNiks3Remotes(remotes []*protobuf.Niks3Remote) []*protobuf.Niks3Remote {
	updated := make([]*protobuf.Niks3Remote, 0)
	for _, r := range remotes {
		if r != nil && r.Updated.GetValue() && r.Pininfo != nil && r.Pininfo.StorePath != "" {
			updated = append(updated, r)
		}
	}
	sort.SliceStable(updated, func(i, j int) bool {
		opi := operationRank(updated[i].Pininfo.Operation)
		opj := operationRank(updated[j].Pininfo.Operation)
		if opi != opj {
			return opi < opj
		}
		return updated[i].Name < updated[j].Name
	})
	return updated
}

func operationRank(operation string) int {
	switch operation {
	case types.OperationSwitch:
		return 0
	case types.OperationTest:
		return 1
	default:
		return 2
	}
}

func cloneNiks3Remotes(remotes []*protobuf.Niks3Remote) []*protobuf.Niks3Remote {
	out := make([]*protobuf.Niks3Remote, 0, len(remotes))
	for _, r := range remotes {
		clone := &protobuf.Niks3Remote{
			Name:          r.Name,
			Url:           r.Url,
			FetchedAt:     r.FetchedAt,
			Fetched:       r.Fetched,
			FetchErrorMsg: r.FetchErrorMsg,
			Updated:       r.Updated,
		}
		if r.Pininfo != nil {
			clone.Pininfo = &protobuf.PinInfo{
				Name:      r.Pininfo.Name,
				StorePath: r.Pininfo.StorePath,
				Url:       r.Pininfo.Url,
				Operation: r.Pininfo.Operation,
			}
		}
		out = append(out, clone)
	}
	return out
}
