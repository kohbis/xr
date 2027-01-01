---
name: xr
description: >
  Multi-repo workspace CLI. Use this skill whenever the user mentions "xr", or when
  a task involves cross-repository search, diff, comparison, tree visualization,
  running a command in every repository, git worktrees across repositories,
  the pull requests of a task that spans repositories (their state and checks),
  cleaning up worktrees whose work was merged or abandoned,
  adding/removing/listing/syncing workspace repositories, importing the
  repositories of a GitHub organization, checking the workspace setup, or
  managing .gitignore for a multi-repo workspace. Also use when repos.yaml is
  referenced.
---

# xr — Agent Skills Reference

What an agent can do with the `xr` CLI across a multi-repository workspace. Flags and examples are on `xr --help` and `xr <cmd> --help`; this file is which command to run, and the constraints that are easy to get wrong. `xr skill` prints this file.

## Workspace model

Repositories are declared in `repos.yaml` and materialized under one workspace directory (default `./repos`).

| Type | How it works | When to use |
|------|-------------|-------------|
| `clone` | `git clone` (default) | remote URL |
| `symlink` | symlink to a local path | repo already on disk |

A source starting with `/` or `~` is a `symlink` when `type` is omitted; any other source is a `clone`. `name` and `path` must be unique (`path` defaults to `name`). Unknown keys are ignored. Omit `branch` to leave that repository's checkout unchanged. A repository may set optional `tags`; `-t` on `exec`, `search`, `diff`, `repo list`, `repo sync`, and `worktree` keeps repositories that have any of the given tags, and together with `-r` or sync's repo names both filters must match. `worktree add` with `-t` selects the repositories without prompting.

`workspace` and `worktrees` are resolved relative to the config file. Without `--config`, xr uses the nearest `repos.yaml` at or above the working directory, including from inside a managed repository. `xr init` is the exception: it takes `-f` / `--file`, not `--config`.

## Which command

| Goal | Command |
|------|---------|
| Bootstrap unattended | `xr repo sync --clone-missing --update` |
| Match branches (does not fetch) | `xr repo sync` |
| Match branches, fetch and pull | `xr repo sync --update` |
| Import repos already on disk | `xr repo import` |
| Import a GitHub org's repos | `xr repo import --github OWNER -r NAME --yes` (`--dry-run` lists names; without `-r` it prompts), then `xr repo sync --clone-missing` |
| Add or remove one repo | `xr repo add -s org/repo` (ssh; `--protocol https`) / `xr repo remove` |
| List status | `xr repo list` |
| Run a command in each repo | `xr exec -- <command>` |
| Search file contents | `xr search PATTERN` |
| Search a branch, tag or commit without checking it out | `xr search --rev REV PATTERN` |
| git diff / a file / commit messages | `xr diff` / `file` / `pattern` / `history` |
| Worktrees | `xr worktree` |
| Pull request of each worktree | `xr worktree list --pr` |
| Branches that have no worktree, with their upstream | `xr branch list` (`--pr` for pull requests) |
| Clean up finished worktrees | `xr repo sync --update --prune`, then `xr worktree prune --merged --pr-merged --closed --delete-branch --dry-run`, then the same with `--yes` |
| Delete finished branches that have no worktree | `xr repo sync --update --prune`, then `xr branch prune --merged --pr-merged --closed --dry-run`, then the same with `--yes` |
| Absolute path of each repo | `xr exec -- sh -c 'echo "$XR_REPO_NAME $XR_REPO_PATH"'` |
| Run / search / diff in a task's worktrees | `xr exec --worktree GLOB -- <command>` (also `search`, `diff`) |
| Everything a task changed | `xr diff --worktree GLOB --from-base` |
| Directory layout | `xr tree` |
| Ignore the workspace directory | `xr repo gitignore` |
| Check tools, config, and drift from repos.yaml | `xr doctor` |
| Another workspace | `xr --config PATH <command>` |

## A task across repositories

A task is a branch name shared by the repositories it touches; xr stores nothing else about it.

1. `xr repo sync --update` so origin is current, then `xr worktree add feat-x -r api -r web --create`. The branch starts from `origin/<branch>` of each repository's repos.yaml `branch`.
2. Work and test in the task's worktrees: `xr exec --worktree 'feat-x*' -- go test ./...`, `xr search --worktree 'feat-x*' PATTERN`, `xr diff --worktree 'feat-x*' --from-base` (everything since the base, commits included; without `--from-base` only unstaged changes). To move the task onto the current origin: `xr repo sync --update`, then `xr exec --worktree 'feat-x*' -- sh -c 'git rebase "$XR_REPO_BASE"'`.
3. Open pull requests per repository (for example `xr exec --worktree 'feat-x*' -- gh pr create --fill`), then follow them with `xr worktree list -b 'feat-x*' --pr --json`. `xr branch list -b 'feat-x*'` lists the task's branches that have no worktree; together the two lists are the whole task.
4. Once they are merged or closed: `xr repo sync --update --prune`, then `xr worktree prune --merged --pr-merged --closed -b 'feat-x*' --delete-branch --dry-run`. Check the listed worktrees, then run the same command with `--yes` in place of `--dry-run`. Branches of the task without a worktree are left; delete them with `xr branch prune --merged --pr-merged --closed -b 'feat-x*' --dry-run`, then the same with `--yes`.

## Running unattended

- `xr init` prompts and refuses `--non-interactive`. Materialize a committed `repos.yaml` with `xr repo sync --clone-missing`.
- `--non-interactive` fails instead of prompting. `--yes` confirms writes and destructive actions (`repo import`, `repo remove`, `repo gitignore`, `worktree remove`, `worktree prune --merged` / `--pr-merged` / `--closed`, `branch prune`).
- `xr repo sync` prompts on a dirty checkout unless `--allow-dirty` or `--yes` is set. `--jobs` above 1 cannot prompt, so pass one of those or dirty repositories are skipped.
- `XR_JOBS=N` sets the default of `--jobs` for every command that has it; `-j` still wins and output is the same. `repo sync` uses it only when it has nothing to prompt for (`--yes`, `--non-interactive`, `--json`, or no terminal); otherwise it syncs one repository at a time.
- Commands that report per-repository results (`repo sync`, `exec`, `worktree add` / `remove` / `prune`, `branch prune`, `search`, `diff pattern`) exit non-zero when any repository failed. A repository missing from the workspace is skipped, not failed. `repo list` always exits 0.
- `xr doctor` exits non-zero only when a required tool is missing or `repos.yaml` cannot be parsed. A workspace that has not been cloned, a missing or logged-out `gh`, no config at all, or a repository that drifted from its `repos.yaml` entry (other branch, other `origin`, symlink elsewhere or dangling, not a git repository) are warnings and exit 0. Drift is listed per repository under the `repositories` check (`issues` in `--json`).

## Constraints

**`xr exec`** runs the command directly, with no shell. Pipelines need `xr exec -- bash -c '...'`. Each repository gets `XR_REPO_NAME`, `XR_REPO_PATH` and `XR_REPO_BASE` (the ref its work starts from, such as `origin/main`; empty when repos.yaml has no `branch` and `origin/HEAD` is not set). Git's repository-local variables (`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, ...) are not passed on, so each child sees its own repository. `--fail-fast` does not start the command in repositories that have not started after one fails; with `--jobs`, repositories already running finish.

**`xr search`** searches files git knows about (tracked, plus untracked that are not ignored) and skips binaries. It does not search inside submodules; add their repositories to `repos.yaml` for that. A directory git does not manage is searched whole, ignored files included. A glob with no separator matches the file name at any depth (`*.go`); one with a separator matches the relative path (`cmd/*.go`). `-g` may be repeated (a file has to match one), and a leading `!` excludes files or whole directories (`-g '!*_test.go' -g '!vendor'`), winning over the rest. `*` does not match a `/`. `-l` prints only the files with matches; with `--json` they are in `data.files` (`repo`, `file`, `matches`) in place of `data.matches`. `--regex` takes Go's RE2 syntax (no backreferences or lookaround; `\d` and `\w` are ASCII). Results are the same whatever `-j` is set to.

`xr search --rev REV` searches the committed files of a revision instead of the working tree; `origin/HEAD` is the default branch of each repository. origin is as of the last fetch, so run `xr exec -- git fetch origin` first. Symbolic links and submodules are not searched. A repository without that revision is reported as failed.

**Worktrees** are the pair `(repository, branch)`. Nothing is stored in `repos.yaml`; group a task with a branch-name glob. `add` without `--repo` prompts. The model, layout, and branch resolution are on `xr worktree --help`. `add --create` without `--base` starts from `origin/<branch>`, so fetch first (`xr repo sync --update`) or the branch starts from a stale commit. After merges: `xr repo sync --update --prune`, then `xr worktree prune --merged --dry-run`, then the same with `--yes`. `--merged` removes worktrees whose branch landed in origin's default branch (merge, squash or rebase) and keeps any with commits that did not land. Add `--pr-merged` to also remove worktrees whose pull request was merged on GitHub. It catches a squash merge that `--merged` misses: the local branch is behind the pull request's head, and that head is gone from origin. Add `--closed` to also remove worktrees whose pull request was closed without merging. Both keep a branch with commits that are not in the pull request's head. Without `-b`, `prune` acts on every finished worktree, not only the task's. That includes a long-lived branch such as `develop` once it is merged into the default branch with a merge commit, because git cannot tell it from a finished task branch. Pass the task's glob with `-b` to scope it. Run it with `--dry-run` first: `--yes` removes every listed worktree without asking. Removed worktrees are printed per repository, and in `--json` they are in `data.outcomes` with `repo`, `branch`, `path` and `status`. `prune` keeps the local branch unless `--delete-branch` is given. With it, `branch_deleted` is true for each deleted branch. A branch with commits made after the check is kept, and that worktree is reported as failed.

`exec`, `search` and `diff` (every mode) take `--worktree GLOB` to run on the worktrees of the selected repositories whose branch matches, instead of the workspace checkouts: `xr exec --worktree 'feat-x*' -- go test ./...`. Each worktree is reported as `repo@branch` (also `XR_REPO_NAME` in `exec`); `-r` / `-t` still choose the repositories. A glob that matches nothing runs nothing and exits 0.

**GitHub flags** (`worktree list --pr`, `branch list --pr`, `worktree prune --pr-merged` / `--closed`, `branch prune --pr-merged` / `--closed`, `repo import --github`) read GitHub through `gh` and need it installed and logged in. A repository whose origin is not on GitHub is reported, not failed. `XR_NO_GH=1` turns `gh` off: those flags fail and nothing else changes.

**`xr repo gitignore`** does not write `.gitignore` unless `--yes` is passed or the prompt is answered.

## Tracing

When `OTEL_EXPORTER_OTLP_ENDPOINT` is set, xr exports its own spans (command, then repository, then each `git` / `gh` / `diff` / `exec` process; a process that belongs to no repository sits under the command). xr reads the `OTEL_*` variables, or, if any `XR_OTEL_*` variable is set, only the `XR_OTEL_*` ones. Claude Code does not pass `OTEL_*` to its Bash commands, so there set `XR_OTEL_EXPORTER_OTLP_ENDPOINT` in the `env` of `settings.json`; with its tracing on, xr's spans then nest under the tool span through `TRACEPARENT`. Process spans are named by program (plus the subcommand for `git` and `gh`), never by arguments. A failed export prints one `xr: exporting traces:` line to stderr and changes neither the exit status nor `--json` output.

## Structured output

| Command | `--json` | `--report` |
|---------|----------|------------|
| `xr repo list` | yes | no |
| `xr repo sync` | yes | yes |
| `xr repo import` | yes (needs `--dry-run` or `--yes`) | no |
| `xr search`, `xr exec`, `xr doctor` | yes | no |
| `xr worktree list` / `add` / `remove` / `prune` | yes | no |
| `xr branch list` / `prune` | yes | no |
| `xr diff`, `xr diff file` / `pattern` / `history` | yes | yes |

Prefer `--json` when the next step reads the result. `--no-color` keeps logs free of ANSI sequences. `xr repo sync --json` also disables prompts.

Every `--json` output has the same top-level keys: `command`, `summary` (counts), `repos` (one `name` and `status` per repository, plus `error` when it has one and per-repository counts in `metrics` when the command has them), `data` (the command's own payload) and `duration_ms`. `xr repo list --json` looks like this:

```json
{
  "command": "repo list",
  "summary": { "repositories": 2 },
  "repos": [
    { "name": "api", "status": "ok" },
    { "name": "web", "status": "missing", "error": "missing in workspace" }
  ],
  "data": {
    "rows": [
      { "name": "api", "type": "symlink", "tags": "backend", "branch": "main", "current": "main", "status": " ", "path": "api", "source": "repos-src/api" },
      { "name": "web", "type": "clone", "tags": "", "branch": "main", "current": "-", "status": "!", "path": "web", "source": "git@example.com:org/web.git" }
    ]
  },
  "duration_ms": 12
}
```

- `duration_ms` at the top level is the wall time of the whole command in milliseconds. `repos[].duration_ms` is the milliseconds xr spent working on that repository (under `--jobs`, its own wall time, not the command's), so it shows which repository made a command slow. It is the time xr spent on that repository's own step, and absent when there was no such step: the repository is missing from the workspace, was cancelled before it started (`exec --fail-fast`), or, for `worktree prune` and `branch prune`, was only judged by the finished check, whose time (including any `gh` lookups) is in the top-level `duration_ms`. `worktree` and `branch` commands report a repository that is not available in the workspace as a failed outcome with a duration. `repo list`, `doctor`, `worktree list`, `branch list` and `repo import` report none per repository. A run under a millisecond reports `0`.
- `xr diff --json` gives each repository status `changed`, `unchanged` or `failed`, and what git printed in `data.diffs[]` (`repo`, `output`, `stderr` when git warned or failed, `error` when the repository failed). A patch can be large: pass `-- --stat` or `-- --name-only` to see the extent first.
- `xr search --json` lists every searched repository in `repos[]`, in configuration order, with status `matched`, `no_matches` (`metrics.matches` is `0`) or `failed`.
- Read a repository's state from `repos[].status` (`ok`, `missing` or `failed`). `data.rows[].status` is the marker printed in the table.
- `data.rows[].path` is the `path` from `repos.yaml`, relative to the workspace directory. It is not an absolute path. `XR_REPO_PATH` in `xr exec` is the absolute path.
- `data.rows[].tags` is one comma-separated string.
