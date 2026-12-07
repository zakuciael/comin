{
  config,
  pkgs,
  lib,
  ...
}:
let
  cfg = config;
  yaml = pkgs.formats.yaml { };
  fetcher = cfg.services.comin.fetcher;
in
rec {
  cominConfig = {
    hostname = cfg.services.comin.hostname;
    state_dir = "/var/lib/comin";
    fetcher = {
      type = fetcher.type;
    }
    // lib.optionalAttrs (fetcher.type == "git") {
      git = {
        repository_type = fetcher.git.repositoryType;
        repository_subdir = fetcher.git.repositorySubdir;
        submodules = fetcher.git.submodules;
        system_attr = fetcher.git.systemAttr;
        remotes = fetcher.git.remotes;
        gpg_public_key_paths = fetcher.git.gpgPublicKeyPaths;
      }
      // (lib.optionalAttrs (fetcher.git.sshAllowedSignersPath != null) {
        ssh_allowed_signers_path = fetcher.git.sshAllowedSignersPath;
      });
    }
    // lib.optionalAttrs (fetcher.type == "niks3") {
      niks3 = {
        remotes = lib.mapAttrs (
          _name: remote: {
            url = remote.url;
            operation = remote.operation;
            poller = remote.poller;
          }
        ) fetcher.niks3.remotes;
      };
    };
    exporter = {
      listen_address = cfg.services.comin.exporter.listen_address;
      port = cfg.services.comin.exporter.port;
    };
    grpc = {
      unix_socket_path = cfg.services.comin.grpc.unix_socket_path;
      unix_socket_mode = cfg.services.comin.grpc.unix_socket_mode;
      unix_socket_group = cfg.services.comin.grpc.unix_socket_group;
    };
    build_confirmer = cfg.services.comin.buildConfirmer;
    deploy_confirmer = cfg.services.comin.deployConfirmer;
    retention = cfg.services.comin.retention;
    eval_timeout = cfg.services.comin.evalTimeout;
    build_timeout = cfg.services.comin.buildTimeout;
    build_attempts_limit = cfg.services.comin.buildAttemptsLimit;
    build_retry_timer = cfg.services.comin.buildRetryTimer;
  }
  // (lib.optionalAttrs (cfg.services.comin.postDeploymentCommand != null) {
    post_deployment_command = cfg.services.comin.postDeploymentCommand;
  })
  // (lib.optionalAttrs (cfg.services.comin.postBuildCommand != null) {
    post_build_command = cfg.services.comin.postBuildCommand;
  });
  cominConfigYaml = yaml.generate "comin.yaml" cominConfig;
}
