# xr

Cross-repository search & management CLI.

`xr` manages multiple repositories as a single workspace using git clones and symlinks, and provides tools to search, inspect, and compare across them.

## Installation

### Homebrew (macOS / Linux)

```sh
brew install kohbis/xr/xr
```

### go install

```sh
go install github.com/kohbis/xr@latest
```

### Shell completion

```sh
# bash (install bash-completion if completions do not load)
source <(xr completion bash)

# zsh
source <(xr completion zsh)
```

`xr completion --help` covers fish and powershell.

## Prerequisites

`xr` shells out to `git` and `diff` (both required) and, optionally, `rg` and `gh`. Without ripgrep, `xr search` uses a built-in fallback and returns the same results. `gh` is used only by the flags that read GitHub (such as `xr worktree list --pr`), which fail without it or when `XR_NO_GH=1` is set. After install, `xr doctor` reports what is missing.

## Setup

```sh
cp repos.yaml.example repos.yaml
```

```yaml
workspace: ./repos       # directory where repos will be placed
worktrees: ./worktrees   # directory for git worktrees (optional, this is the default)

repositories:
  - name: project-a
    source: git@github.com:user/project-a.git
    branch: main
    tags: [backend, go]

  - name: local-lib
    source: /path/to/local-lib  # local path -> symlink
```

Field rules are commented in [`repos.yaml.example`](./repos.yaml.example). Directories named in the file are resolved relative to the file, so `xr --config PATH ...` behaves the same from any working directory.

## Usage

Flags, examples, and per-command behavior are on `xr --help` and `xr <cmd> --help`.

| Goal | Command |
|------|---------|
| Create the workspace | `xr init` |
| Materialize without prompts | `xr repo sync --clone-missing --update` |
| Match branches | `xr repo sync` |
| Run a command in every repo | `xr exec -- go test ./...` |
| Search | `xr search PATTERN` |
| Search every default branch without checking it out | `xr search --rev origin/HEAD PATTERN` |
| Compare a file | `xr diff file PATH` |
| Worktree in selected repos | `xr worktree add BRANCH -r NAME` |
| Everything a task changed | `xr diff --worktree 'BRANCH*' --from-base` |
| Pull requests of a task | `xr worktree list -b 'BRANCH*' --pr` |
| Clean up a task's finished worktrees | `xr worktree prune --merged --pr-merged --closed -b 'BRANCH*' --delete-branch` |
| Delete finished branches that have no worktree | `xr branch prune --merged --pr-merged --closed -b 'BRANCH*'` |
| Import a GitHub organization's repos | `xr repo import --github OWNER` |
| Another workspace | `xr --config PATH repo list` |

`xr init` is interactive and selects its config with `-f` / `--file`. Every other command uses the global `--config`. For CI or agents, bootstrap with `xr repo sync --clone-missing` instead of `init`.

Global flags (`--config`, `--no-color`, `--non-interactive`, `--yes`) are listed by `xr --help`.

## Tracing with OpenTelemetry

xr exports traces when `OTEL_EXPORTER_OTLP_ENDPOINT` (or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`) is set, and does nothing different otherwise. Each command is a span. Where a command works on one repository at a time, that repository is a child span, and the `git`, `gh`, `rg`, `diff` or `xr exec` process run for it is a span under it. `worktree prune` and `branch prune` add one `repo <name>` span per worktree or branch they check, with `xr.worktree.branch` set, and `worktree list --pr` one per branch whose pull request it looks up. A process that belongs to no repository (some `diff` modes, `doctor`, `repo list`, `tree`, listing worktrees and branches, and resolving targets) sits directly under the command span. If the caller sets `TRACEPARENT`, xr's spans join the caller's trace, and `xr exec` passes the process span of the command it runs on to that command.

xr reads the `OTEL_*` variables, or, if any `XR_OTEL_*` variable is set, only the `XR_OTEL_*` ones (so a vendor's `OTEL_EXPORTER_OTLP_HEADERS` never goes to xr's endpoint). In a shell or CI, set the standard names:

```sh
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
```

To see where an agent's `Bash: xr ...` time went, turn on Claude Code's tracing and give xr the same OTLP/HTTP endpoint. Put xr's variables in the `env` of Claude Code's `settings.json` with the `XR_` prefix, because Claude Code does not pass `OTEL_*` variables to the commands its Bash tool runs:

```json
{
  "env": {
    "CLAUDE_CODE_ENABLE_TELEMETRY": "1",
    "CLAUDE_CODE_ENHANCED_TELEMETRY_BETA": "1",
    "OTEL_TRACES_EXPORTER": "otlp",
    "OTEL_EXPORTER_OTLP_PROTOCOL": "http/json",
    "OTEL_EXPORTER_OTLP_ENDPOINT": "http://localhost:4318",
    "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://localhost:4318"
  }
}
```

Only OTLP over HTTP is supported (`http/json` or `http/protobuf` are both sent as JSON). If `OTEL_TRACES_EXPORTER=otlp` is set and the protocol is `grpc` (or not one xr knows), xr prints a warning and exports nothing; without `OTEL_TRACES_EXPORTER` it stays silent, so `OTEL_*` variables set for other tools cost no stderr line. A failed export prints one line to stderr and never changes the exit status or `--json` output. The export times out after 3 seconds (`OTEL_EXPORTER_OTLP_TIMEOUT`, in milliseconds, overrides it) and does not follow redirects.

A process span is named after its program, plus the subcommand for `git` and `gh` (`git fetch`, `gh pr`); arguments are never in the name. Set `XR_OTEL_LOG_DETAILS=1` to record each process's full command line, which may hold secrets. Each process span records `process.exit.code`, except one whose process never started or was killed by a signal; an exit code the command uses as an answer (`diff` 1, `rg` 1, `git merge-base --is-ancestor` 1) is not an error.

A TraceQL query for the repositories that failed:

```
{ resource.service.name = "xr" && span.xr.repo.status = "failed" }
```

## For AI Agents

- **Using `xr`**: see [`SKILL.md`](./SKILL.md). `xr skill` prints it.
- **Contributing to `xr`**: see [`AGENTS.md`](./AGENTS.md).
