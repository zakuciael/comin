package cmd

import (
	"os"
	"path"
	"time"

	brokerPkg "github.com/nlewo/comin/internal/broker"
	"github.com/nlewo/comin/internal/builder"
	"github.com/nlewo/comin/internal/config"
	"github.com/nlewo/comin/internal/deployer"
	executorPkg "github.com/nlewo/comin/internal/executor"
	"github.com/nlewo/comin/internal/fetcher"
	"github.com/nlewo/comin/internal/http"
	"github.com/nlewo/comin/internal/manager"
	"github.com/nlewo/comin/internal/prometheus"
	"github.com/nlewo/comin/internal/repository"
	"github.com/nlewo/comin/internal/scheduler"
	"github.com/nlewo/comin/internal/server"
	storePkg "github.com/nlewo/comin/internal/store"
	"github.com/nlewo/comin/internal/types"
	"github.com/nlewo/comin/pkg/protobuf"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

var configFilepath string

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Run comin to deploy your published configurations",
	Run: func(cmd *cobra.Command, args []string) {
		cfg, err := config.Read(configFilepath)
		if err != nil {
			logrus.Error(err)
			os.Exit(1)
		}

		if err := os.MkdirAll(cfg.StateDir, os.ModePerm); err != nil {
			logrus.Errorf("Failed to create the state dir %s: %s", cfg.StateDir, err)
			return
		}
		// TODO: this could be removed from release > 0.9.0.
		//
		// Previous comin versions didn't correctly set the
		// permissions of the /var/lib/comin folder. This
		// means we need to explicitly chown them to fix this
		// for existing comin deployments.
		if err := os.Chmod(cfg.StateDir, 0755); err != nil {
			logrus.Errorf("Failed to chmod the state dir %s: %s", cfg.StateDir, err)
			return
		}

		metrics := prometheus.New()
		storeFilename := path.Join(cfg.StateDir, "store.json")
		gcRootsDir := path.Join(cfg.StateDir, "gcroots")
		broker := brokerPkg.New()
		broker.Start()
		store, err := storePkg.New(broker, storeFilename, gcRootsDir, cfg.Retention.DeploymentBootEntryCapacity, cfg.Retention.DeploymentSuccessfulCapacity, cfg.Retention.DeploymentAnyCapacity)
		if err != nil {
			logrus.Error(err)
			os.Exit(1)
		}
		if err := store.Load(); err != nil {
			logrus.Errorf("Ignoring the state file %s because of the loading error: %s", storeFilename, err)
		}
		metrics.SetBuildInfo(cmd.Version)

		var lastDeployment *protobuf.Deployment
		if ok, ld := store.LastDeployment(); ok {
			lastDeployment = ld
			metrics.SetDeploymentInfo(protobuf.GenerationMetricRef(ld.Generation), ld.Status)
		}

		sched := scheduler.New()
		var executor executorPkg.Executor
		var f fetcher.Fetcher
		var builderRepoPath, builderRepoDir, builderSystemAttr string
		var builderSubmodules bool
		configurationOperations := manager.ConfigurationOperations{}

		switch cfg.Fetcher.Type {
		case types.FetcherTypeNiks3:
			executor, err = executorPkg.NewNiks3()
			if err != nil {
				logrus.Error(err)
				os.Exit(1)
			}
			f = fetcher.NewNiks3Fetcher(cfg.Fetcher.Niks3, broker)
			f.Start(cmd.Context())
			sched.FetchNiks3Remotes(f, cfg.Fetcher.Niks3.Remotes)
		default:
			gitConfig := config.MkGitConfig(cfg)
			builderRepoPath = gitConfig.Path
			builderRepoDir = gitConfig.Dir
			builderSystemAttr = cfg.Fetcher.Git.SystemAttr
			builderSubmodules = gitConfig.Submodules

			executor, err = executorPkg.NewGit(cfg.Fetcher.Git.RepositoryType, gitConfig.Path, gitConfig.Submodules)
			if err != nil {
				logrus.Error(err)
				os.Exit(1)
			}

			var mainCommitId string
			if lastDeployment != nil && lastDeployment.Generation != nil {
				if git := lastDeployment.Generation.GetSource().GetGit(); git != nil {
					mainCommitId = git.MainCommitId
				}
			}
			repo, err := repository.New(gitConfig, mainCommitId, metrics)
			if err != nil {
				logrus.Errorf("Failed to initialize the repository: %s", err)
				os.Exit(1)
			}
			gitFetcher := fetcher.NewGitFetcher(repo, broker)
			gitFetcher.Start(cmd.Context())
			f = gitFetcher
			sched.FetchRemotes(f, cfg.Fetcher.Git.Remotes)

			for _, r := range cfg.Fetcher.Git.Remotes {
				configurationOperations[r.Name] = make(map[string]string)
				configurationOperations[r.Name][r.Branches.Main.Name] = r.Branches.Main.Operation
				configurationOperations[r.Name][r.Branches.Testing.Name] = r.Branches.Testing.Operation
			}
		}

		machineId, err := executor.ReadMachineId()
		if err != nil {
			logrus.Error(err)
			os.Exit(1)
		}

		builder := builder.New(store, executor, broker, builderRepoPath, builderRepoDir, builderSystemAttr, cfg.Hostname, builderSubmodules, time.Duration(cfg.EvalTimeout)*time.Second, time.Duration(cfg.BuildTimeout)*time.Second, cfg.BuildAttemptsLimit, time.Duration(cfg.BuildRetryTimer)*time.Second, cfg.PostBuildCommand)
		deployer := deployer.New(store, executor.Deploy, lastDeployment, cfg.PostDeploymentCommand, broker)

		mode, err := manager.ParseMode(cfg.BuildConfirmer.Mode)
		if err != nil {
			logrus.Error(err)
			os.Exit(1)
		}
		buildConfirmer := manager.NewConfirmer(broker, mode, time.Duration(cfg.BuildConfirmer.AutoDuration)*time.Second, "build")
		buildConfirmer.Start()
		mode, err = manager.ParseMode(cfg.DeployConfirmer.Mode)
		if err != nil {
			logrus.Error(err)
			os.Exit(1)
		}
		deployConfirmer := manager.NewConfirmer(broker, mode, time.Duration(cfg.DeployConfirmer.AutoDuration)*time.Second, "deploy")
		deployConfirmer.Start()

		mgr := manager.New(store, metrics, sched, f, builder, deployer, machineId, cfg.Hostname, executor, buildConfirmer, deployConfirmer, broker, configurationOperations)

		http.Serve(mgr,
			metrics,
			cfg.ApiServer.ListenAddress, cfg.ApiServer.Port,
			cfg.Exporter.ListenAddress, cfg.Exporter.Port)

		srv := server.New(broker, mgr, cfg.Grpc.UnixSocketPath, cfg.Grpc.UnixSocketMode, cfg.Grpc.UnixSocketGroup)
		grpcServer, socket, err := srv.Init()
		if err != nil {
			logrus.Errorf("GRPC server didn't start because of initialisation error: %s", err)
		} else {
			go srv.Start(grpcServer, socket)
		}

		prometheus.Subscribe(broker, &metrics)

		mgr.Run(cmd.Context())
	},
}

func init() {
	runCmd.PersistentFlags().StringVarP(&configFilepath, "config", "", "", "the configuration file path")
	_ = runCmd.MarkPersistentFlagRequired("config")
	rootCmd.AddCommand(runCmd)
}
