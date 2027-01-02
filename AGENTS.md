# AGENTS.md

This file provides guidance for AI assistants **contributing to the `xr` codebase** (adding features, fixing bugs, reviewing code). It covers architecture, conventions, and CI requirements for development work.

For using the `xr` CLI as an agent tool across a multi-repository workspace, see @SKILL.md instead.

## Project Overview

`xr` is a Go CLI tool for managing multiple Git repositories as a single workspace. It uses git clones and symlinks to organize repos, and provides cross-repository search, comparison, and tree visualization.

## Design Principles

These decide whether a feature belongs in `xr` and what shape it takes. A change that departs from one should say why in its pull request.

- **git and repos.yaml are the source of truth.** `xr` keeps no state of its own (no database, cache, or metadata files); what it reports is derived from git and the config on each run.
- **Build on tools every environment has.** `xr` runs `git` and `diff` across repositories rather than reimplementing them. A tool that is not universally installed may only be optional, with a fallback that returns the same result; see External Runtime Dependencies. `xr search` is implemented in Go rather than through ripgrep: two engines read regular expressions differently (`\d` is Unicode in one and ASCII in the other), so their results could not be kept the same.
- **GitHub features are opt-in.** Pull request state and organization listings are not in git, so no fallback can return them. A feature that needs them may use `gh`, as long as it is enabled by an explicit flag, fails with a clear error when `gh` is missing or the repository is not on GitHub, and no command or flag that exists without it changes behavior. Setting `XR_NO_GH` turns `gh` off even where it is installed, so those features then fail the same way; check `github.Available()` before anything that could run `gh`. Do not use `gh` to improve a result git can already produce (for example, merge detection in `xr worktree prune --merged`): the result would then depend on whether `gh` is installed. `xr worktree prune --pr-merged` is a separate opt-in flag for the case git cannot see (a local branch behind a pull request head that was deleted from origin), so `--merged` results never depend on `gh`.
- **Reach for existing mechanisms first.** Before adding a concept (a config key, an entity, a grouping), check whether tags, branch-name filters, or an existing command already express it. New concepts are allowed when they do not, but the pull request should show why.
- **Telemetry is opt-in and invisible.** Traces are exported only when the standard `OTEL_*` variables, or, if any `XR_OTEL_*` variable is set, only their `XR_OTEL_*` twins (which exist because Claude Code strips `OTEL_*` from Bash commands), name an endpoint; a protocol xr cannot send warns only when `OTEL_TRACES_EXPORTER=otlp` asked for traces. xr adds no state of its own, never writes telemetry to stdout, and an export failure is one line on stderr that never changes the exit status. With no endpoint, behavior is byte-for-byte unchanged.
- **Automation is a first-class user.** A command is designed to run unattended as well as at a terminal: `--json`, exit status, and non-interactive behavior follow the conventions below.

## Environment Setup

Prerequisites for development:
- **Go 1.27+** — required to build and test
- **golangci-lint** — required for `make lint` and CI, and must itself be built with Go 1.27 or newer: an older build refuses the module rather than linting it
- **git** — required for clone operations and tests

## Development Workflow

### Building

```sh
make build        # produces ./xr binary
go build ./...    # verify all packages compile
```

### Testing

```sh
make test         # runs go test ./...
go test ./...     # equivalent
```

All logic packages in `internal/` have corresponding `_test.go` files. Tests are table-driven using standard `testing` package. There is no external test framework.

### Linting

```sh
make lint         # runs golangci-lint (check only)
make lint-fix     # same, but apply auto-fixes (linters + formatters such as gofmt)
```

Enabled linters: `errcheck`, `govet`, `ineffassign`, `staticcheck`, `unused`. Enabled formatters: `gofmt`.

All errors must be checked — do not silently discard errors.

### CI

CI runs on every push to `main` and on pull requests targeting `main`:
1. `go build ./...`
2. `go vet ./...`
3. `go test ./...`
4. `golangci-lint run`

All four must pass before merging.

## Key Conventions

### Error handling

- Always wrap errors with context using `fmt.Errorf("context: %w", err)`.
- Return errors up the call stack; print them at the CLI boundary (`cmd/` layer).
- Never use `panic` for expected error conditions.

### Package boundaries

- `cmd/` contains only CLI wiring (flags, args, output). Business logic belongs in `internal/`.
- `internal/` packages are independent and do not import each other, except for the shared ones: `config`, `git`, `github`, `pathsafe` and `telemetry` may be imported anywhere (git wraps the git binary and github the gh binary, so nothing else shells out to them directly; `pathsafe` holds the one check that a derived path stays inside its directory; `telemetry` is how any package that runs a process or works on a repository records a span, and it imports only the standard library), `output` is imported by the packages that render long-running progress (`runner`, `workspace`), and `parallel` by the ones that implement `--jobs` (`diff`, `runner`, `search`, `workspace`, `worktree`) — none of them as a general utility grab-bag.
- New commands go in `cmd/`; new logic goes in `internal/`.
- A function in `internal/` that runs a process, directly or through another function, takes `ctx context.Context` first and passes it on. `cmd/` hands it `cmd.Context()`, which carries the trace. Wrap each process in `telemetry.StartProcess`, pass the context it returns to `telemetry.Environ` for the child, list in its `okCodes` any exit code the caller treats as an answer (for git, use the `...OK` helpers), and keep arguments out of span names. Wrap each per-repository unit of work in `telemetry.StartRepo` / `EndRepo`.
- For git interactions in internal packages, prefer `internal/git` helpers over direct `exec.Command("git", ...)`.
- `xr` unsets git's repository-local variables (`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, ...) once at startup (`git.UnsetLocalEnv`, called from `cmd.execute`): exported by a git hook or `git rebase -x`, they would make every repository resolve to the one they name. Do not scrub per subprocess. Test packages that shell out to git call `git.UnsetLocalEnv()` from `TestMain`. The config-passing variables (`GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_<n>`, `GIT_CONFIG_VALUE_<n>`, `GIT_CONFIG_PARAMETERS`) are kept.

### Adding a new command

1. Create `cmd/<name>.go` (or `cmd/<parent>/<name>.go` for subcommands).
2. Define a `*cobra.Command` and register it in the parent command's `init()` or `AddCommand` call.
3. Keep the command file thin: parse flags, call `internal/` functions, handle output.
4. Add the command to the `root.go` (or parent `cmd.go`) `init()` function.

### Adding a new `xr repo` subcommand

1. Create `cmd/repo/<name>.go`.
2. Register the command in `cmd/repo/cmd.go`'s `init()`.

### Worktrees

`internal/worktree` manages git worktrees. The user-facing model is `xr worktree --help`. In code:

- Do not add a task or group type. The unit is `(repository, branch)`; grouping is a branch-name filter, and `git worktree list --porcelain` is the source of truth. Nothing is written to repos.yaml.
- `Manager.PathFor` is the only place the layout `<cfg.Worktrees>/<repo.Path>/<branch>` is derived.
- `Manager.RepoDir` resolves symlink repos to their real location before git runs.
- Paths are validated to stay inside the worktree directory; empty parents are removed on cleanup.
- Whether a worktree or branch is finished (`--merged`, `--pr-merged`, `--closed`) is decided only in `Manager.Finished`, which `xr worktree prune` (on `Manager.List` entries) and `xr branch prune` (on `Manager.Branches` entries) share. `Manager.Branches` lists local branches no worktree has checked out, leaving out the configured branch and the branch `origin/HEAD` points to; `xr branch list` shows the same set, so what it lists is what `branch prune` considers.
- Pull request state reaches worktrees only through `Manager.AttachPullRequests`, which `list --pr` and `Manager.Finished` share. It goes through `Manager.FindPullRequest` when set, so tests stub that (or `run` inside `internal/github`) and never run the real `gh`. `Finished` counts an entry as finished by its pull request only when its tip is contained in the pull request's head; `git.ContainedInPullHead` decides that with git, fetching `refs/pull/<N>/head` when the head is missing locally.
- `git.DefaultBase` is the one place the base of a repository's work is resolved, shared by `add --create` (through `defaultBase`, which adds a `HEAD` fallback), `xr diff --from-base` and `XR_REPO_BASE` in `xr exec`. `Finished` (`--merged`) compares against `origin/<repo.Branch>`, else `origin/HEAD`; it differs only when the configured branch is not on origin, where `DefaultBase` names the local branch. Change them together.
- `--worktree GLOB` on `exec`, `search` and `diff` is wired in `cmd/targets.go` (`resolveTargets`): it turns the matching `Manager.List` entries into a view of the config whose repositories are named `repo@branch` with an absolute `Path` (`Branch` stays the one in repos.yaml), and hands that to `runner`, `search` and `diff` with an empty workspace directory. Those packages must not learn about worktrees (`internal/worktree` is not a shared package); add a selector there, not a second code path in the internals. Like `WithTags`, the view must never be saved.

### Config (repos.yaml)

The config is loaded via `internal/config.Load(path)` and saved via `config.Save(path, cfg)`. In `cmd/`, use `config.LoadCommand(cmd)` / `config.CommandPath(cmd)` rather than reading the `--config` flag by hand.

Without `--config`, `CommandPath` resolves to the nearest `repos.yaml` at or above the working directory (`config.FindPath`), so commands work from inside a repository of the workspace. The walk does not stop at a repository boundary, since the config sits above the repositories it manages. When no config exists anywhere above, it falls back to `repos.yaml` in the working directory — the path where `xr repo import` would create one.

A loaded config records its own path (`Config.Path`). `workspace` and `worktrees` are resolved relative to that file's directory through `Config.Root()`, `WorkspaceDir()` and `WorktreesDir()`; commands must go through these rather than `filepath.Abs(cfg.Workspace)`, so `xr --config other/repos.yaml ...` behaves the same from any working directory.

`normalize()` infers `symlink` for a source starting with `/` or `~` (otherwise `clone`), fills an empty `path` from `name`, rejects a repeated `name` or `path`, ignores unknown keys, and treats an empty `branch` as "do not check out". `workspace` defaults to `./repos`, `worktrees` to `./worktrees`. `Config.WithTags` returns a view for selecting repositories — the same config when no tags are given, otherwise a shallow copy of those matching any tag — and must never be passed to `config.Save`; `normalize()` trims each tag and rejects an empty tag or a tag repeated within one repository.

### Output

Use `internal/output` for terminal formatting and machine-readable output: ANSI helpers, `SyncPrinter` (streams progress and records the same steps for JSON), `CommandResult` / `RepoResult`, and `PrintJSON` / `WriteJSONFile`. `--no-color` disables ANSI sequences.

`internal/` packages must not write to stdout or stderr on their own — a command with `--json` has to keep stdout clean, and tests should not have to capture pipes. Give the caller the content instead, in whichever of these three shapes fits:

- **return the rendered text**, for pure formatting (`structure.Render`);
- **return a result**, for per-repository work whose outcome the caller reports or serializes (`worktree.Result`, `workspace.ScanResult.Warnings`, `diff.GitDiffResult`, `diff.PatternResult.Error`, `search.Options.OnRepoSearched`);
- **take an injected writer or printer**, for long-running progress that must stream (`workspace.Workspace.Printer`, the `*output.SyncPrinter` passed through sync).

Failures belong in the returned result as an `Error` field rather than as a placeholder string inside the data (never `"(no git history available)"` in a results slice), so the `cmd/` layer can decide between a warning, a JSON `status: failed`, and the exit status.

### Non-interactive and automation flags

When adding/changing commands that prompt users, provide explicit non-interactive behavior:
- `--non-interactive` (global) disables TTY prompts
- `--yes` (global) opts into destructive or confirm-required actions
- in non-interactive mode, commands should return clear errors instead of waiting for input

Read the flags through `internal/interactive` (`ShouldPrompt` / `Yes`, or `ConfirmOrYes` for a plain confirmation), not by inspecting the flag set in each command. Per-command prompt behavior is on that command's `--help`. Constraints that are easy to break while editing:

- `--jobs` above 1 cannot prompt: workers do not share stdin. Route concurrency through `internal/parallel` (below).
- `xr init` stays interactive. The unattended bootstrap is `xr repo sync --clone-missing`.
- `--force` does not mean the same thing everywhere: `xr repo remove --force` skips confirmation, `xr worktree remove --force` discards uncommitted changes.

### Exit status

A command that prints per-repository results must exit non-zero when any repository failed, so callers can gate on the exit status without parsing output. Return `exitcode.Failed(cmd)` after printing the summary: it silences cobra's error and usage output and exits with status 1. Repositories missing from the workspace are skipped, not failed. This applies to `repo sync`, `exec`, `worktree add` / `remove` / `prune`, `branch prune`, `search` and `diff pattern`; `repo list --json` reports a missing repository as `status: missing` and a broken one as `failed`, but lists always exit 0.

### JSON/report output conventions

Prefer a consistent automation story across commands:
- `--json` for structured stdout output
- `--report <path>` for structured file output when the command produces aggregate results (for example, the `xr diff` modes)
- include per-repository status and summary counts when applicable

Which commands accept `--json` or `--report` is on each command's `--help`. `xr repo sync --json` sets `SyncOptions.Quiet` and reads per-repository outcomes from `SyncResult.Repos`, which `output.SyncPrinter` records as it prints; it also disables prompts.

`internal/search` matches each line with Go's `regexp` (`matcher.line`). `listFiles` (built on `git.ListFiles`) is the file set of a working-tree search, and `--rev` reads the files of a commit from git (`git.ListBlobs`, `git.ReadBlobs`); both go through the same `matcher` and `searchContent`, and results are sorted per repository. Go's `regexp` is slow next to a byte scan, so `compileMatcher` adds faster tests run first: a literal every match must contain, else the pattern over the whole file with `(?m)`. Such a test may let through a file or line that does not match, but must never reject one that does: extend `TestCompileMatcher_NeverSkipsAMatchingFile` when changing them, and `TestSearchRepo_Cases`, which also checks that `--rev` agrees with the working tree, when changing what a search returns.

Warnings from `internal/` scans must not be printed from inside the package: `internal/search` reports each repository's duration and error through `Options.OnRepoSearched` and `internal/diff.SearchPattern` returns them in `PatternResult.Error`, so the `cmd/` layer can keep `--json` output clean. `internal/diff` scans only the files git knows about (`git.ListFiles`: tracked plus untracked, not ignored) and returns results in configuration order.

### Commit messages

Follow Conventional Commits format as seen in the git log:
```
type(scope): description
```
Common types: `feat`, `fix`, `refactor`, `test`, `docs`, `build`, `chore`.

Keep commit messages and pull request descriptions to the change itself. Do not
add tool or session links (for example a Claude Code session URL): they are
noise in the history, and a session link is an internal reference that does not
belong in a public repository. Authorship belongs in a `Co-Authored-By` trailer,
so a pull request description does not need to repeat it.

### Documentation

`--help` is the canonical reference for flags and per-command behavior; `README.md` and `SKILL.md` point to it rather than restating it. A few behaviors are documented in more than one place — tracing in `README.md`, `SKILL.md` and the root `--help` Environment section, and the task/prune workflow in all three — so a change to one of them updates every copy in the same pull request. `SKILL.md` is embedded into the binary (`//go:embed` in `main.go`), so it ships with the release it describes.

## Dependencies

Minimal by design. Four direct dependencies:
- `github.com/spf13/cobra` — CLI framework
- `github.com/spf13/pflag` — flag-set introspection for shell completion, used only by `internal/shellcomp`
- `gopkg.in/yaml.v3` — YAML parsing
- `github.com/charmbracelet/huh` — TTY select, multi-select and confirm prompts, used only by `internal/interactive` (`xr repo add`, `xr repo remove`, `xr repo import`, `xr repo sync`, `xr repo gitignore`, `xr worktree add/remove/prune`, `xr branch prune`). It replaced `promptui`, which is no longer maintained and had no multi-select

Do not add new dependencies without strong justification. Prefer standard library.

## Release Process

Releases are fully automated via GoReleaser triggered by version tags:

```sh
# Create a tag (must be on main, in sync with origin/main)
make tag V=1.2.3

# Push tag to trigger release workflow
git push origin v1.2.3
# or use:
make release V=1.2.3  # tags and pushes in one step
```

`make release-dry-run` runs `goreleaser release --snapshot --clean` to verify the GoReleaser config locally without tagging or publishing.

The release workflow publishes:
- GitHub Release with archives and checksums
- Homebrew formula to `kohbis/homebrew-xr`

Changelog excludes unscoped `docs:`, `test:` and `chore:` commits; scoped ones such as `test(config): ...` still appear.

## Scope & Boundaries

- Do not edit generated or vendored files: `dist/`, `go.sum`.
- Do not edit `.goreleaser.yaml` or `.github/workflows/release.yml` unless specifically asked — these affect the public release pipeline.
- `repos.yaml` is user-specific workspace config and should not be committed. Use `repos.yaml.example` for documentation purposes.

## External Runtime Dependencies

`xr` shells out to `git` and `diff` (required) and `gh` (optional; only the GitHub features use it, see Design Principles). `internal/doctor` is where that list is checked (`xr doctor`). A tool added here gains a check there, marked required or optional to match: only a missing required tool or an unparsable config is a failure. A workspace that has not been materialized, a missing optional tool, and a repository that drifted from its repos.yaml entry (`repositoriesCheck`: branch, `origin` URL, symlink target, not a git repository) are warnings that still exit 0 — the commands keep working on such a repository, so doctor reports the drift rather than gating on it. Per-repository findings go in `Check.Issues`, not in `Detail`.

### Concurrency (`--jobs`)

`internal/parallel` is the single implementation of "run N items concurrently, keep the order":

- `parallel.Run(n, jobs, stdout, stderr, fn)` gives each item its own buffers and flushes them in index order, so a concurrent run produces byte-identical output to a sequential one.
- `parallel.Results(n, jobs, fn)` is the counterpart for work that returns a value rather than writing output (`internal/search`): the results come back in index order, and the `cmd/` layer reports them itself. Per-repository callbacks such as `search.Options.OnRepoSearched` must then be invoked from that ordered walk, not from inside a worker.
- Below two effective workers it passes the real streams through, so output still streams live.
- stdout and stderr are buffered separately; redirection must keep working. Subprocess output must be routed to the matching stream (see `output.SyncPrinter.Writer` / `ErrWriter`) rather than folded into one.

New commands that gain `--jobs` should use this package rather than growing their own worker pool.
