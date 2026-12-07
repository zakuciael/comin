package scheduler

import (
	"fmt"
	"time"

	"github.com/go-co-op/gocron/v2"
	"github.com/nlewo/comin/internal/fetcher"
	"github.com/nlewo/comin/internal/types"
	"github.com/sirupsen/logrus"
)

type Scheduler struct {
	s gocron.Scheduler
}

func New() Scheduler {
	s, _ := gocron.NewScheduler()

	sched := Scheduler{
		s: s,
	}
	go sched.s.Start()
	return sched
}

func (s Scheduler) FetchRemotes(f fetcher.Fetcher, remotes []types.Remote) {
	for _, remote := range remotes {
		if remote.Poller.Period != 0 {
			logrus.Infof("scheduler: starting the period job for the remote '%s' with period %ds", remote.Name, remote.Poller.Period)
			name := remote.Name
			_, _ = s.s.NewJob(
				gocron.DurationJob(
					time.Duration(remote.Poller.Period)*time.Second,
				),
				gocron.NewTask(
					func() {
						logrus.Debugf("scheduler: running task for remote %s", name)
						f.TriggerFetch([]string{name})
					},
				),
				gocron.WithSingletonMode(gocron.LimitModeReschedule),
				gocron.WithName(fmt.Sprintf("fetch-remote-%s", name)),
			)
		}
	}
}

func (s Scheduler) FetchNiks3Remotes(f fetcher.Fetcher, remotes map[string]types.Niks3Remote) {
	for name, remote := range remotes {
		if remote.Poller.Period != 0 {
			logrus.Infof("scheduler: starting the period job for the niks3 remote '%s' with period %ds", name, remote.Poller.Period)
			remoteName := name
			_, _ = s.s.NewJob(
				gocron.DurationJob(
					time.Duration(remote.Poller.Period)*time.Second,
				),
				gocron.NewTask(
					func() {
						logrus.Debugf("scheduler: running task for niks3 remote %s", remoteName)
						f.TriggerFetch([]string{remoteName})
					},
				),
				gocron.WithSingletonMode(gocron.LimitModeReschedule),
				gocron.WithName(fmt.Sprintf("fetch-niks3-remote-%s", remoteName)),
			)
		}
	}
}
