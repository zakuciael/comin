# Research: main vs nlewo/comin#207 gap inventory

Date: 2026-12-06  
Repo context: `/run/media/zakuciael/Shared/Forks/comin` product baseline `origin/main` @ `d1fba021462e8bba69ada2547640ae67d8d10a92`  
PR: [nlewo/comin#207](https://github.com/nlewo/comin/pull/207) head `153f466f8b52d6add4f76426da401a31bfa33648` (`niks3`)  
PR merge-base with `nlewo/main`: `c4754207e4947bd38ab6ca33b671a43d94a95712` (~75 commits behind current `main`)  
Branch: `research/02-main-vs-pr207-gap`

## Question

Against `zakuciael/comin` current `main` and the file/behavior inventory of [nlewo/comin#207](https://github.com/nlewo/comin/pull/207), what is the concrete gap list an implementer must cover when rewriting niks3 support fresh rather than cherry-picking that PR?

## Verdict

**Cherry-picking #207 is not viable**: the PR is ~75 commits behind `main` and collides with post-base work (build retry / attempts limit, post-build command, grpc socket mode/group, manager update detection without `Fetched.Updated`, cancelled eval/build statuses, access-token reload, etc.). Rewrite on current `main`.

**Almost none of #207’s niks3 surface exists on `main`.** `main` already has the pre-207 foundation (`internal/fetcher.GitFetcher`, protobuf `Fetcher`/`Source`/`Event.Fetched` oneofs with **git-only** arms). Everything niks3-specific — types nesting, proto messages, Niks3Fetcher/Executor, generation factory, manager switch, module renames, tests — is still a gap.

**#207 itself is incomplete as an end-to-end wiring reference** (`cmd/run.go` never selects niks3; scheduler stays `*GitFetcher`; manager deploy path still assumes `Source.Git`; module omits poller/operation on niks3 remotes; `comin-config.nix` typo `fetcher.nixk3`). Treat #207 as a **shape inventory**, not a drop-in patch. See also [03-pr207-runtime-behavior.md](./03-pr207-runtime-behavior.md).

---

## Baseline relationship

| Fact | Value | Source |
|------|-------|--------|
| Local `origin/main` | `d1fba02` | `git rev-parse origin/main` |
| PR tip | `153f466` | [PR 207](https://github.com/nlewo/comin/pull/207); `git rev-parse nlewo/niks3` |
| PR merge-base | `c475420` (“protobuf: add oneof in the Fetcher”) | `git merge-base nlewo/niks3 nlewo/main` |
| Commits on `main` since base | ~75 | `git rev-list --count c475420..origin/main` |
| PR file count | 31 paths (+1658 / −514) | `gh pr view 207 --repo nlewo/comin` |

PR commits (oldest→newest): Introduce niks3 fetcher → Generation from Niks3 → Rename `executor.New`→`NewGit` → Move git config under Fetcher → Move git config in Nix module → `Build` gains `outPath` → Add niks3 executor.

---

## Implementer touch list (by area)

Legend: **Missing** = not on `main`; **Adapt** = on `main` but must change for niks3 / for #207’s shape while preserving newer `main` APIs; **PR-only / incomplete** = present in #207 but unfinished or wrong; **Do not port** = #207 delta that would regress current `main`.

### 1. Go packages — new files (Missing)

| Path | Role in #207 | `main` today |
|------|----------------|--------------|
| [`internal/fetcher/fetcher.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/fetcher.go) | `Fetcher` interface (`Start`, `IsFetching`, `TriggerFetch`, `GetState`) | Absent; only [`git.go`](internal/fetcher/git.go) + test |
| [`internal/fetcher/niks3.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/niks3.go) | HTTP GET pin → `PinInfo`; publish `Event.Fetched` with `Niks3Status` | Absent |
| [`internal/fetcher/niks3_test.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/fetcher/niks3_test.go) | `TestFetch*`, `TestNiks3FetcherStart`, `TestNiks3FetcherUpdatedComparison` | Absent |
| [`internal/executor/niks3.go`](https://github.com/nlewo/comin/blob/153f466f8b52d6add4f76426da401a31bfa33648/internal/executor/niks3.go) | Eval = pin `store_path`; Build = `nix-store -r`; Deploy = Linux deploy helper | Absent |

### 2. Config / types (Missing → nest under `fetcher`)

| Touch | #207 intent | `main` today | Implementer note |
|-------|-------------|--------------|------------------|
| [`internal/types/types.go`](internal/types/types.go) | Add `Fetcher{Type,Git,Niks3}`, `GitFetcher`, `Niks3Fetcher`, `Niks3Remote{URL,Poller}`; move git remote/repo fields off `Configuration` top-level | Flat `Configuration` with `RepositoryType`, `Remotes`, etc. | Preserve `main`-only fields (`PostBuildCommand`, `BuildAttemptsLimit`, `BuildRetryTimer`, `Grpc.UnixSocketMode/Group`) **outside** or beside the nest — #207 dropped several of these |
| [`internal/config/config.go`](internal/config/config.go) | Read/defaults via `config.Fetcher.Git.*`; validate `fetcher.type` ∈ `{git,niks3}`; `MkGitConfig` from nested git | Top-level remotes/repo | **Adapt**: keep token-path loading / defaults; gate `RepositoryType` validation so niks3 mode does not require a git repo type (#207 still always validates git repo type — fix while rewriting) |
| [`internal/config/configuration.yaml`](internal/config/configuration.yaml) + [`config_test.go`](internal/config/config_test.go) | Example + golden nested under `fetcher:` | Flat YAML | Rewrite fixtures |

`Niks3Remote` in #207 Go types has **no `operation`**; Nix module niks3 remote is **URL-only** (no poller either). Map preference expects per-remote `operation` — that is **beyond #207**, not a cherry-pick.

### 3. Protobuf (Missing arms)

Extend [`pkg/protobuf/services.proto`](pkg/protobuf/services.proto) then regenerate `services.pb.go` / gRPC stubs as the repo usually does:

| Message / field | #207 addition | `main` |
|-----------------|---------------|--------|
| `Event.Fetched.Type` | `Niks3Status niks3Status = 4` | only `GitRepositoryStatus` |
| `Source.source` | `PinInfo niks3 = 2` | only `Git git` |
| `Fetcher.status` | `Niks3Status niks3_status = 3` | only `git_repository_status` |
| New | `Niks3Remote`, `PinInfo`, `Niks3Status` | absent |

Do **not** blindly replace `services.pb.go` from the PR tip — regenerate against current proto (Builder still has `build_retry_at`, etc. on `main`).

### 4. Manager / builder / store / executor (Adapt)

| Touch | Gap vs `main` |
|-------|----------------|
| [`internal/store/generation.go`](internal/store/generation.go) | **Add** `NewGenerationFromNiks3` (pick latest `PinInfo.UpdatedAt`). **Rename** `NewGeneration` → `NewGenerationFromGit` but **keep** `main`’s `buildAttemptsLimit` / attempt fields — #207’s signature is older |
| [`internal/manager/manager.go`](internal/manager/manager.go) | **Add** `Fetched` type switch: git (verified) vs niks3 → generation + `Eval`. **Adapt** to `main`’s update detection (`lastFetchedCommitId` / branch testing — #207 used `fetched.Updated` which `main` removed for git in `5876596`). Deploy/`BuildDone` paths still call `Source.GetGit()` and `getOperationFromConfigurationOperations` — **must** gain a niks3 operation path (#207 barely touches this; still git-shaped) |
| Manager / scheduler typing | Still `*fetcher.GitFetcher` on `main` and on PR tip. Introduce interface (or dual constructors) so niks3 can be injected |
| [`internal/scheduler/scheduler.go`](internal/scheduler/scheduler.go) | Still `FetchRemotes(*GitFetcher, []types.Remote)`. Need a poll path for niks3 remotes (`map` + `Poller`) — **not in #207** |
| [`internal/executor/executor.go`](internal/executor/executor.go) (+ `nix.go`, `nix_flake.go`, `utils.go`, `cmd/build.go`) | #207: `Build(ctx, drvPath, outPath, …)` and rename `New` → `NewGit`. **`main` Build still has no `outPath`**; `Buildator` does not pass `generation.OutPath`. Required for Niks3 `nix-store -r` |
| [`internal/builder/builder.go`](internal/builder/builder.go) | Pass `outPath` into `Build`. **Do not port** #207’s removal of retry / post-build / attempts — keep `main` builder constructor |
| [`cmd/run.go`](cmd/run.go) | **Missing wiring even in #207**: always `NewGitFetcher` / `executor.New(…)`. Implementer must branch on `fetcher.type` → `NewNiks3Fetcher` + `executor.NewNiks3`, schedule niks3 remotes, and avoid requiring a git repository when type is niks3 |

### 5. NixOS module renames (Missing)

| Touch | #207 | `main` |
|-------|------|--------|
| [`nix/module-options.nix`](nix/module-options.nix) | Nest under `services.comin.fetcher.{type,git,niks3}`; `mkRenamedOptionModule` from top-level `repositorySubdir` / `repositoryType` / `submodules` / `systemAttr` / `remotes` (and keep older `flakeSubdirectory`→`repositorySubdir` rename) | Flat options including newer `buildAttemptsLimit`, `buildRetryTimer`, grpc mode/group, `postBuildCommand` |
| [`nix/comin-config.nix`](nix/comin-config.nix) | Emit nested YAML `fetcher.*` | Flat keys | Fix #207 typo `fetcher.nixk3` → `fetcher.niks3`; keep emitting `main`-only keys |
| [`nix/module.nix`](nix/module.nix) | Not in PR file list, but **Adapt**: today walks `cfg.services.comin.remotes` for auth/units — retarget to `fetcher.git.remotes` when nested |
| [`nix/darwin-module.nix`](nix/darwin-module.nix) | Untouched by #207 | Likely needs same option path awareness if it references remotes |
| [`docs/generated-module-options.md`](docs/generated-module-options.md) | Regenerated in PR | Regenerate after module change |
| [`flake.nix`](flake.nix) | Commented `vms = import ./nix/tests` hook | Optional; VM tests commented “cant run on GitHub” |

### 6. Tests (Missing + Adapt)

| Touch | Notes |
|-------|-------|
| `internal/fetcher/niks3_test.go` | Port/rewrite coverage themes from #207 (HTTP JSON parse, start/publish, updated_at comparison) — **and** align HTTP body contract with [01 findings](./01-niks3-pin-http-api.md) (plain-text `/pins/{name}` vs #207 JSON unmarshal) |
| `internal/config/config_test.go`, `internal/builder/builder_test.go`, `internal/manager/manager_test.go`, `internal/store/store_test.go` | Update call sites for nested config / `NewGenerationFromGit` / Build signature |
| `nix/tests/{default,git,git-deprecated,niks3}.nix` | Absent on `main`; #207 adds smoke NixOS tests for nested git, deprecated top-level git options, and niks3 enable |

### 7. Peripheral display / status (not in #207 file list — still gaps on `main`)

Git-only assumptions remain in [`cmd/status.go`](cmd/status.go), [`pkg/tui/tui.go`](pkg/tui/tui.go), [`internal/server/server.go`](internal/server/server.go), [`cmd/deployment.go`](cmd/deployment.go), [`cmd/desktop.go`](cmd/desktop.go) (`GetGitRepositoryStatus` / `getGitFromGeneration`). #207 did not update these; a complete niks3 rewrite will need at least non-panic status for `Source.niks3` / `Fetcher.niks3_status`.

---

## What `main` already has (do not re-land from #207)

These landed at/before the PR base or later on `main`; they are **not** niks3 gaps:

- `internal/fetcher` package with `GitFetcher` (rename from Repository-era fetcher) — see history around `9d2d9de` / `c475420`
- Protobuf `Fetcher` / `Source` / `Event.Fetched` **oneof scaffolding** (git arm only)
- Broker-driven manager subscription to fetched events
- Later `main`-only features #207 lacks: build retry/attempts, post-build command, grpc socket mode/group, eval/build canceled statuses, manager local commit update detection, etc.

---

## Suggested implementation order

1. Proto (`PinInfo`, `Niks3*`, `Source`/`Fetcher`/`Fetched` arms) + regenerate.  
2. Types + config nest + module renames/`comin-config.nix` (keep `main` extras).  
3. `executor.Build` `outPath` plumbing + `Niks3` executor.  
4. `Niks3Fetcher` (+ interface) + scheduler poll for niks3 remotes.  
5. Store `NewGenerationFromNiks3` / rename FromGit; manager fetch+deploy operation paths.  
6. `cmd/run.go` type switch wiring.  
7. Tests (Go unit + optional `nix/tests`) and status/TUI hardening.

---

## Sources

- [nlewo/comin#207](https://github.com/nlewo/comin/pull/207) — PR metadata, file list, description  
- Tree at `153f466f8b52d6add4f76426da401a31bfa33648` — PR tip blobs cited above  
- Local `origin/main` @ `d1fba021462e8bba69ada2547640ae67d8d10a92` — gap confirmation via `git show` / working tree  
- `git diff c475420...nlewo/niks3` — pure PR delta vs its base  
- Related research: [01-niks3-pin-http-api.md](./01-niks3-pin-http-api.md), [03-pr207-runtime-behavior.md](./03-pr207-runtime-behavior.md)
