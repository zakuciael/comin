// The manager is in charge of managing relationship between
// components. Basically, it receives new commits from the fetcher,
// call the builder to evaluate and build them. Finally, it submits
// these builds to the deployer.

package manager

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/nlewo/comin/internal/broker"
	"github.com/nlewo/comin/internal/builder"
	"github.com/nlewo/comin/internal/deployer"
	"github.com/nlewo/comin/internal/executor"
	"github.com/nlewo/comin/internal/fetcher"
	"github.com/nlewo/comin/internal/prometheus"
	"github.com/nlewo/comin/internal/scheduler"
	"github.com/nlewo/comin/internal/store"
	"github.com/nlewo/comin/internal/types"
	"github.com/nlewo/comin/pkg/protobuf"
	"github.com/sirupsen/logrus"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type Manager struct {
	// The machine id of the current host. It is used to ensure
	// the optionnal machine-id found at evaluation time
	// corresponds to the machine-id of this host.
	machineId string

	// The hostname of the current host.
	Hostname string

	stateRequestCh chan struct{}
	stateResultCh  chan *protobuf.State

	needToReboot bool

	prometheus      prometheus.Prometheus
	storage         *store.Store
	scheduler       scheduler.Scheduler
	Fetcher         fetcher.Fetcher
	Builder         *builder.Builder
	deployer        *deployer.Deployer
	executor        executor.Executor
	BuildConfirmer  *Confirmer
	DeployConfirmer *Confirmer

	configurationOperations ConfigurationOperations

	isSuspended bool

	// Store the last fetched repository state to detect updates
	lastFetchedCommitId        string
	lastFetchedBranchIsTesting *wrapperspb.BoolValue

	// Pending niks3 pins waiting for eval/build, ordered switch-then-test then name.
	pendingNiks3Pins []*protobuf.PinInfo
	niks3PipelineBusy bool

	broker       *broker.Broker
	brokerEvents chan *protobuf.Event
}

func filterEvents(event *protobuf.Event) bool {
	_, ok := event.Type.(*protobuf.Event_Fetched_)
	return ok
}

func New(s *store.Store,
	p prometheus.Prometheus,
	sched scheduler.Scheduler,
	f fetcher.Fetcher,
	builder *builder.Builder,
	deployer *deployer.Deployer,
	machineId string,
	hostname string,
	executor executor.Executor,
	buildConfirmer *Confirmer,
	deployConfirmer *Confirmer,
	broker *broker.Broker,
	configurationOperations ConfigurationOperations,
) *Manager {

	m := &Manager{
		machineId: machineId,
		Hostname:  hostname,

		stateRequestCh:          make(chan struct{}),
		stateResultCh:           make(chan *protobuf.State),
		prometheus:              p,
		storage:                 s,
		scheduler:               sched,
		Fetcher:                 f,
		Builder:                 builder,
		deployer:                deployer,
		executor:                executor,
		BuildConfirmer:          buildConfirmer,
		DeployConfirmer:         deployConfirmer,
		broker:                  broker,
		configurationOperations: configurationOperations,
		brokerEvents:            broker.SubscribeWithFilter("manager", filterEvents),
	}
	return m
}

func (m *Manager) GetState() *protobuf.State {
	m.stateRequestCh <- struct{}{}
	return <-m.stateResultCh
}

func (m *Manager) toState() *protobuf.State {
	return &protobuf.State{
		NeedToReboot:    wrapperspb.Bool(m.needToReboot),
		IsSuspended:     wrapperspb.Bool(m.isSuspended),
		Builder:         m.Builder.State(),
		Deployer:        m.deployer.State(),
		Fetcher:         m.Fetcher.GetState(),
		Store:           m.storage.GetState(),
		BuildConfirmer:  m.BuildConfirmer.status(),
		DeployConfirmer: m.DeployConfirmer.status(),
	}
}

func (m *Manager) DeploymentLatestSubmit(operation string) error {
	latest := m.storage.GetDeploymentLastest()
	if latest == nil {
		return fmt.Errorf("manager: no previous deployment")
	}
	if operation == "" {
		operation = latest.OperationSubmitted
	}
	reason := fmt.Sprintf("The latest deployment %s has been resubmitted with operation %s", latest.Uuid, operation)
	m.deployer.Submit(latest.Generation, operation, true, reason)
	return nil
}

func (m *Manager) Suspend() error {
	if m.isSuspended {
		return fmt.Errorf("the manager is already suspended")
	}
	if err := m.Builder.Suspend(); err != nil {
		return err
	}
	m.deployer.Suspend("manager has been manually suspended")
	m.isSuspended = true
	m.broker.Publish(&protobuf.Event{Type: &protobuf.Event_Suspend_{Suspend: &protobuf.Event_Suspend{}}, CreatedAt: timestamppb.New(time.Now().UTC())})
	return nil
}

func (m *Manager) Resume(ctx context.Context) error {
	if !m.isSuspended {
		return fmt.Errorf("the manager is not suspended")
	}
	if err := m.Builder.Resume(ctx); err != nil {
		return err
	}
	m.deployer.Resume()
	m.isSuspended = false
	m.broker.Publish(&protobuf.Event{Type: &protobuf.Event_Resume_{Resume: &protobuf.Event_Resume{}}, CreatedAt: timestamppb.New(time.Now().UTC())})
	return nil
}

func (m *Manager) operationForGeneration(generation *protobuf.Generation) string {
	if generation.Source != nil && generation.Source.GetNiks3() != nil {
		operation := generation.Source.GetNiks3().Operation
		if operation == "" {
			return types.OperationSwitch
		}
		return operation
	}
	git := generation.Source.GetGit()
	if git == nil {
		return types.OperationTest
	}
	return m.getOperationFromConfigurationOperations(git.SelectedRemoteName, git.SelectedBranchName)
}

func (m *Manager) enqueueNiks3Updates(status *protobuf.Niks3Status) {
	for _, remote := range fetcher.SortUpdatedNiks3Remotes(status.Remotes) {
		m.pendingNiks3Pins = append(m.pendingNiks3Pins, remote.Pininfo)
	}
}

func (m *Manager) startNextNiks3Generation(ctx context.Context) {
	if m.niks3PipelineBusy || len(m.pendingNiks3Pins) == 0 {
		return
	}
	pin := m.pendingNiks3Pins[0]
	m.pendingNiks3Pins = m.pendingNiks3Pins[1:]
	m.niks3PipelineBusy = true
	logrus.Infof("manager: a generation is evaluating for niks3 remote %s path %s", pin.Name, pin.StorePath)
	generation := m.storage.NewGenerationFromNiks3(pin, m.Builder.GetBuildAttemptsLimit())
	if err := m.Builder.Eval(ctx, &generation); err != nil {
		logrus.Error(err)
		m.niks3PipelineBusy = false
		m.startNextNiks3Generation(ctx)
	}
}

func (m *Manager) finishNiks3PipelineStep(ctx context.Context) {
	m.niks3PipelineBusy = false
	m.startNextNiks3Generation(ctx)
}

func isNiks3Generation(g *protobuf.Generation) bool {
	return g != nil && g.Source != nil && g.Source.GetNiks3() != nil
}

func (m *Manager) maybeFinishNiks3PipelineStep(ctx context.Context, g *protobuf.Generation) {
	if g == nil {
		if m.niks3PipelineBusy {
			m.finishNiks3PipelineStep(ctx)
		}
		return
	}
	if isNiks3Generation(g) {
		m.finishNiks3PipelineStep(ctx)
	}
}

// FetchAndBuild fetches new commits. If a new commit is available, it
// evaluates and builds the derivation. Once built, it pushes the
// generation on a channel which is consumed by the deployer.
func (m *Manager) FetchAndBuild(ctx context.Context) {
	go func() {
		for {
			select {
			case e := <-m.brokerEvents:
				if fetched := e.GetFetched(); fetched != nil {
					if status := fetched.GetNiks3Status(); status != nil {
						m.enqueueNiks3Updates(status)
						m.startNextNiks3Generation(ctx)
						continue
					}
					rs := fetched.GetGitRepositoryStatus()
					if rs == nil {
						continue
					}
					// Check if the repository has been updated by comparing with last fetched state
					updated := m.lastFetchedCommitId != rs.SelectedCommitId ||
						(m.lastFetchedBranchIsTesting != nil && rs.SelectedBranchIsTesting != nil &&
							m.lastFetchedBranchIsTesting.GetValue() != rs.SelectedBranchIsTesting.GetValue())
					if !updated {
						continue
					}
					// Update the stored state for next comparison
					m.lastFetchedCommitId = rs.SelectedCommitId
					m.lastFetchedBranchIsTesting = rs.SelectedBranchIsTesting
					if fetched.Verified {
						logrus.Infof("manager: a generation is evaluating for commit %s", rs.SelectedCommitId)
						generation := m.storage.NewGeneration(m.Builder.GetHostname(), m.Builder.GetRepositoryDir(), m.Builder.GetSystemAttr(), rs, m.Builder.GetBuildAttemptsLimit())
						err := m.Builder.Eval(ctx, &generation)
						if err != nil {
							logrus.Error(err)
						}
					} else {
						logrus.Infof("manager: the commit %s is not evaluated because it is not signed", rs.SelectedCommitId)
					}
				}
			case generationUUID := <-m.Builder.EvaluationDone:
				generation, err := m.storage.GenerationGet(generationUUID)
				if err != nil {
					logrus.Error(err)
					m.maybeFinishNiks3PipelineStep(ctx, nil)
					continue
				}
				if generation.EvalErr != "" {
					m.maybeFinishNiks3PipelineStep(ctx, &generation)
					continue
				}
				if generation.MachineId != "" && m.machineId != generation.MachineId {
					logrus.Infof("manager: the comin.machineId %s is not the host machine-id %s", generation.MachineId, m.machineId)
					m.maybeFinishNiks3PipelineStep(ctx, &generation)
				} else {
					logrus.Infof("manager: the build of the generation %s is submitted", generation.Uuid)
					m.BuildConfirmer.Submit(generationUUID)
				}
			case generationUUID := <-m.BuildConfirmer.confirmed:
				m.Builder.SubmitBuild(ctx, generationUUID)

			case generationUUID := <-m.Builder.BuildDone:
				generation, err := m.storage.GenerationGet(generationUUID)
				if err != nil {
					logrus.Error(err)
					m.maybeFinishNiks3PipelineStep(ctx, nil)
					continue
				}
				if generation.BuildErr == "" {
					logrus.Infof("manager: a generation is available for deployment %s", generation.Uuid)
					operation := m.operationForGeneration(&generation)
					if !m.deployer.IsAlreadyDeployed(&generation, operation) {
						m.DeployConfirmer.Submit(generationUUID)
					}
				} else {
					logrus.Debugf("manager: the generation %s is not being deployed because it has the error: %s", generationUUID, generation.BuildErr)
				}
				m.maybeFinishNiks3PipelineStep(ctx, &generation)
			case generationUUID := <-m.DeployConfirmer.confirmed:
				generation, err := m.storage.GenerationGet(generationUUID)
				if err != nil {
					logrus.Error(err)
					continue
				}
				operation := m.operationForGeneration(&generation)
				reason := fmt.Sprintf("The generation %s needs to be deployed", generationUUID)
				m.deployer.Submit(&generation, operation, false, reason)
			}
		}
	}()
}

// ConfigurationOperations is a map describing the operation associated
// to each remote/branch. It is a map looking such as:
// { origin: { main: switch, testing: test }, local { main: switch }
type ConfigurationOperations map[string](map[string]string)

func (m *Manager) getOperationFromConfigurationOperations(remote, branch string) (operation string) {
	operation = types.OperationTest
	branches, ok := m.configurationOperations[remote]
	if !ok {
		logrus.Errorf("manager: could not get the remote %s. Assuming 'test' operation", remote)
		return
	}
	operation, ok = branches[branch]
	if !ok {
		logrus.Errorf("manager: could not get the operation for the branch %s/%s. Assuming test operation", remote, branch)
		return
	}
	return
}

func (m *Manager) Run(ctx context.Context) {
	logrus.Infof("manager: starting with machineId=%s", m.machineId)
	lastDpl := m.deployer.State().Deployment
	if lastDpl != nil {
		m.needToReboot = m.executor.NeedToReboot(lastDpl.Generation.OutPath, lastDpl.Operation)
	}

	m.FetchAndBuild(ctx)
	m.deployer.Run(ctx)

	for {
		select {
		case <-m.stateRequestCh:
			m.stateResultCh <- m.toState()
		case dpl := <-m.deployer.DeploymentDoneCh:
			m.needToReboot = m.executor.NeedToReboot(dpl.Generation.OutPath, dpl.Operation)
			if m.needToReboot {
				e := &protobuf.Event_RebootRequired{Deployment: dpl}
				m.broker.Publish(&protobuf.Event{Type: &protobuf.Event_RebootRequired_{RebootRequired: e}, CreatedAt: timestamppb.New(time.Now().UTC())})
			}
			if dpl.RestartComin.GetValue() {
				// TODO: stop contexts
				logrus.Infof("manager: comin needs to be restarted")
				logrus.Infof("manager: exiting comin to let the service manager restart it")
				os.Exit(0)
			}
		}
	}
}
