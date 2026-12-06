# PR 207 niks3 runtime behavior

Primary source: [nlewo/comin#207](https://github.com/nlewo/comin/pull/207) head `153f466f8b52d6add4f76426da401a31bfa33648` (`niks3` branch). Citations are blob URLs on that commit.

## Intended end-to-end model (as coded in PR pieces)

207 adds an exclusive `fetcher.type` of `git` | `niks3`, a `Niks3Fetcher` that HTTP-GETs pin JSON, a `NewGenerationFromNiks3` path, and a `Niks3` executor where Eval is “store path from pin” and Build is `nix-store -r`. The PR description frames multi-remote pins as a way to try PR closures without pushing to main ([PR body](https://github.com/nlewo/comin/pull/207)).

### Config surface

- Go config nests remotes under `fetcher.{type,git,niks3}` ([`internal/types/types.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/types/types.go)).
- `Niks3Remote` fields in Go: `URL`, optional `Poller` (`period` seconds). **No `operation` field.**
- Nix module `niks3Remote` exposes **only `url`** (no poller, no operation) ([`nix/module-options.nix`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/nix/module-options.nix)).
- Generated YAML writes `fetcher.nixk3.remotes` (typo: `nixk3` not `niks3`) ([`nix/comin-config.nix`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/nix/comin-config.nix)).
- `config.Read` accepts fetcher types `git`|`niks3`, but still always validates `Fetcher.Git.RepositoryType` ∈ {`flake`,`nix`} even when type is niks3 ([`internal/config/config.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/config/config.go)).

### Polling multiple remotes

Designed pieces:

1. `Fetcher` interface: `Start`, `TriggerFetch(remotes []string)`, `GetState` ([`internal/fetcher/fetcher.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/fetcher.go)).
2. `Niks3Fetcher.Start` blocks on `submitRemotes`, then for each submitted name GETs `config.Remotes[name].URL` ([`internal/fetcher/niks3.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/niks3.go)).
3. Existing git scheduler still only takes `*fetcher.GitFetcher` and `[]types.Remote`, and only schedules remotes with non-zero `Poller.Period` ([`internal/scheduler/scheduler.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/scheduler/scheduler.go)).

**Wiring gap:** `cmd/run.go` always constructs `NewGitFetcher`, always calls `sched.FetchRemotes(fetcher, gitConfig.Remotes)`, and never branches on `cfg.Fetcher.Type` / `NewNiks3Fetcher` / `executor.NewNiks3` ([`cmd/run.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/cmd/run.go); PR only retargets git config fields). So the niks3 poll loop is unit-testable via `TriggerFetch` ([`internal/fetcher/niks3_test.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/niks3_test.go)) but **not started by `comin run`.**

### Update detection

On each successful GET ([`niks3.go` `Start`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/niks3.go)):

- Parse JSON `{name, store_path, created_at, updated_at}` into `PinInfo` (RFC3339 or `YYYY-MM-DD`).
- Set remote `Fetched`, `FetchedAt`, clear/set `FetchErrorMsg`.
- `Updated` becomes true if:
  - previous `Pininfo.UpdatedAt` exists and new `UpdatedAt` is **strictly after**, or
  - first fetch / previous had no `UpdatedAt`, and new pin has non-nil `UpdatedAt`.
- Batch flag `updated` is OR across remotes in that `TriggerFetch` batch.
- Publishes `Event.Fetched` with `Niks3Status`, `Updated=<batch>`, `Verified=false`.

Does **not** compare `store_path` changes independent of `updated_at`. Failed remotes do not flip `Updated`.

### Generation creation

On `Fetched` with `Updated` ([`internal/manager/manager.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/manager/manager.go)):

- Git path still requires `Verified`.
- Niks3 path: `NewGenerationFromNiks3(...)` then `Builder.Eval` (no signature check; `Verified` is always false from the fetcher).

`NewGenerationFromNiks3` walks **all** remotes in the status and picks the `PinInfo` with the latest `UpdatedAt`, then stores `Source.Niks3 = that PinInfo` ([`internal/store/generation.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/store/generation.go)). It does not:

- prefer remotes marked `Updated` in this fetch,
- record remote **name**/URL on the Generation (proto `Source.niks3` is bare `PinInfo` — [`services.proto`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/pkg/protobuf/services.proto)),
- nil-guard `remote.Pininfo` before calling `.UpdatedAt`.

### Eval / Build / Deploy

Executor [`internal/executor/niks3.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/executor/niks3.go):

| Step | Behavior |
|------|----------|
| **Eval** | Require `source.GetNiks3()`; return `drvPath=""`, `outPath=StorePath`, `machineId=""` |
| **Build** | `nix-store -r <outPath>` (substitution via configured caches) |
| **Deploy** | Shared Linux `deployLinux(outPath, operation, …)` |

Builder changes pass `outPath` into `Build` so substitution can work without a drv ([`internal/builder/builder.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/builder/builder.go)).

Post-eval, manager still applies git-era machine-id gate: empty `MachineId` skips the mismatch check and proceeds to build confirm ([`manager.go` EvaluationDone](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/manager/manager.go)).

### How deploy `operation` is chosen

Still **git remote/branch only**:

- `cmd/run.go` builds `configurationOperations[remote][branch]` from git remotes’ main/testing `operation`.
- On `BuildDone` / deploy confirm, manager does `generation.Source.GetGit()` then `getOperationFromConfigurationOperations(SelectedRemoteName, SelectedBranchName)`; missing keys default to `"test"` ([`manager.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/manager/manager.go)).

For a niks3 Generation, `GetGit()` is nil → this path is incorrect / unsafe; there is **no** niks3 remote→operation map. Resubmit defaults also only inspect git testing-branch flag (`DeploymentLatestSubmit` on the PR tip).

## Gaps vs map preferences

Map standing preferences (see [map.md](../map.md)): exclusive `fetcher.type`; Niks3 Eval/Build shape as above; **each niks3 remote declares `operation` (`switch`|`test`), default `switch`**; pin JSON body; nested NixOS options.

| Preference / expected runtime | PR 207 reality |
|-------------------------------|----------------|
| Exclusive niks3 run path wired end-to-end | Components exist; **`comin run` never selects niks3 fetcher/executor/scheduler** |
| Per-remote `operation`, default `switch` | **Absent** in Go types, Nix options, manager lookup |
| Poll remotes by period | Go `Poller` on `Niks3Remote`; Nix option missing; scheduler API still git-only; run does not schedule niks3 |
| Multi-remote → one deployable Generation | Newest `UpdatedAt` wins; remote name not stored; nil `Pininfo` risk |
| Pin HTTP JSON | Implemented in fetcher (`store_path`, timestamps) |
| Eval = pin store path; Build = `nix-store -r` | Implemented in `executor.Niks3` |
| Nested `services.comin.fetcher.{type,git,niks3}` | Module shape yes; **YAML key typo `fetcher.nixk3`** |
| Machine id on niks3 | Eval always empty (map already lists as open) |

Additional incompleteness called out by the PR itself: not tested against a real niks3 cache; needs rebase ([PR #207](https://github.com/nlewo/comin/pull/207)).

## Concise runtime diagram (intended vs wired)

```
intended:
  poller → Niks3Fetcher.TriggerFetch(names)
        → GET pin JSON per remote → Updated via updated_at
        → Event.Fetched(Niks3Status, Updated)
        → Manager → NewGenerationFromNiks3 (newest pin)
        → Eval (outPath=store_path) → Build (nix-store -r)
        → Deploy(operation=???)

wired in cmd/run.go on PR tip:
  always GitFetcher + NewGit + git poller + git operation map
```

## Sources

- https://github.com/nlewo/comin/pull/207
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/niks3.go
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/manager/manager.go
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/store/generation.go
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/executor/niks3.go
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/cmd/run.go
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/types/types.go
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/nix/module-options.nix
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/nix/comin-config.nix
- https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/pkg/protobuf/services.proto
