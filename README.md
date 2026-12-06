# AOSplane PR Receipt

[![CI](https://github.com/aosplane-hq/aosplane-receipt/actions/workflows/ci.yml/badge.svg)](https://github.com/aosplane-hq/aosplane-receipt/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**See what your coding agent spent on each pull request.**

AOSplane PR Receipt is a free plugin for [Claude Code](https://claude.com/claude-code)
and [OpenAI Codex](https://openai.com/codex). After each agent turn it reads the
agent's session logs on your machine and keeps one comment on the branch's
GitHub pull request up to date: the estimated API cost, the tokens per model,
and the files and commands the agent touched.

No server, no account, no telemetry. The comment is posted with your own `gh`
login.

## What the pull request shows

The plugin keeps one comment per pull request and edits it as you work. An
example, with made-up numbers:

> ### AOSplane PR Receipt
>
> **$4.63** estimated · 2 sessions (Claude Code 1, Codex 1) · 5.7M tokens · 4 files edited · 6 commands
>
> | Model | Responses | Input | Output | Cache read | Cache write | Cost |
> |---|--:|--:|--:|--:|--:|--:|
> | `claude-opus-5-5` | 64 | 512 | 89.6k | 4.7M | 166.4k | $3.57 |
> | `gpt-5.5` | 18 | 54k | 16.2k | 589.5k | 0 | $1.05 |
> | `claude-haiku-5-5` | 6 | 72 | 3.6k | 54k | 24k | $0.01 |
> | **Total** | 88 | 54.6k | 109.4k | 5.4M | 190.4k | $4.63 |
>
> <details><summary>What the agents did</summary>
>
> **Claude Code** `7c41e2a9` · Dec 4, 09:14–10:48 UTC · 70 responses · $3.58
>
> - Edited
>   - `retry_test.go` +142 −0
>   - `retry.go` +84 −3
>   - `client.go` +12 −5
>   - `README.md` +9 −0
> - Ran
>   - `go test ./...`
>   - `go test -run TestRetry -count=20 ./...`
>   - `go vet ./...`
>   - `git diff --stat`
>   - `go test -race ./...`
> - Read 14 files · 6 searches
>
> **Codex** `019af5c3` · Dec 4, 14:02–14:19 UTC · 18 responses · $1.05
>
> - Edited
>   - `retry.go` +6 −2
> - Ran
>   - `go test ./...`
> - Read 3 files
>
> </details>
>
> <sub>Estimated at list prices (as of 2026-12-06) from local Claude Code and Codex logs; Codex on a ChatGPT plan shows the API-price equivalent. Updated 2026-12-04 14:22 UTC by [AOSplane PR Receipt](https://aosplane.io)</sub>

## Why

- **Reviewers see how the change was made.** Which agent worked on it, which
  files it edited, which commands it ran and whether the tests ran.
- **Cost per change, not per month.** Your provider's invoice tells you what
  the month cost. The receipt tells you what this pull request cost.
- **Nothing to set up.** Install the plugin and open a pull request. It posts
  with the `gh` login you already have.

## Quick start

### Claude Code

```text
/plugin marketplace add aosplane-hq/aosplane-receipt
/plugin install aosplane-pr-receipt@aosplane
```

Start a new session.

### Codex

```bash
codex plugin marketplace add aosplane-hq/aosplane-receipt
codex plugin add aosplane-pr-receipt@aosplane
```

Or run `/plugins` inside Codex and install **AOSplane PR Receipt** from the
`aosplane` marketplace.

Codex runs a plugin's hooks only after you trust them. Open `/hooks` in the
Codex CLI, or **Settings > Hooks** in the desktop app, and trust the
AOSplane PR Receipt hook. Codex asks again after each update of the plugin.

### Then

Work on a branch that has an open pull request. The comment appears after the
agent's next turn, and about 30 seconds after the last turn of a burst.

The first turn after you install or update the plugin downloads the binary in
the background, so the first comment can come one turn later.

## Requirements

- `git`, and the GitHub CLI [`gh`](https://cli.github.com) logged in
  (`gh auth login`) with access to the repository.
- macOS, Linux or Windows, on amd64 or arm64. On Windows the hook runs in Git
  Bash.
- `curl`, to download the binary. With Go on your `PATH`, the plugin builds the
  binary from its own source instead.

## Use it by hand

Ask the agent: "post the PR receipt" or "how much did this PR cost?".

Or run the command yourself. It is `bin/aosplane-receipt` in the plugin folder;
run it by its path, or link it into a folder on your `PATH`.

```bash
aosplane-receipt preview                  # print the receipt, post nothing
aosplane-receipt preview --branch my-fix  # another branch
aosplane-receipt preview --since 72h      # read only the last 72 hours of logs
aosplane-receipt post                     # create or update the comment now
aosplane-receipt post --dry-run           # print the comment for the open PR
aosplane-receipt version
```

## How it works

1. **After each turn.** The plugin's hook runs on `Stop` in Codex, and on
   `Stop` and `SessionEnd` in Claude Code. It starts `aosplane-receipt post`
   in the background and returns, so the agent never waits.
2. **Waits for a quiet moment.** The post waits 30 seconds and gives way if
   another turn ended in the same folder since, so a burst of turns updates
   the comment once. At the end of a Claude Code session it posts at once.
3. **Finds the pull request.** It asks `gh` for an open pull request whose head
   branch is the current branch and whose head repository is the one the
   branch pushes to (the branch's push remote, or `origin`). In a fork
   workflow that is your fork, and the pull request can be on the upstream
   repository. With no open pull request it does nothing.
4. **Reads the logs and posts.** It picks the sessions that belong to the
   branch, prices them, and creates or edits its comment.

### Which sessions count

- **Claude Code** records the git branch and working folder on every log line.
  A line counts when its folder is inside the repository and its branch is the
  pull request's branch.
- **Codex** records the branch when it can, and then the same rule applies.
  When it did not, a session counts when its folder is inside this checkout
  (this worktree, not another one) and it ran no earlier than one hour before
  the branch started.

The branch started at the earliest of: when the branch was created in this
checkout (from git's reflog), the author time of its oldest commit that is not
on the base branch, and when the pull request was opened. Author time survives
amends and rebases, so the window does not shrink.

### How cost is estimated

- Each model response is priced from its token counts: input, output, cache
  reads and cache writes.
- Prices are public API list prices, from a table built into the binary. The
  comment shows the date the table was checked.
- On a ChatGPT plan, Codex usage shows what the same tokens would cost on the
  API. It is not what you paid.
- A model missing from the table shows "—", is named under the table and adds
  nothing to the total.

**How close is it?** We compared the receipt with Claude Code's own cost
totals for 134 sessions. The median session came out 1.6% lower, and 126 of
the 134 were within 5%. The furthest were 54% lower and 37% higher. Claude
Code bills some calls that it never writes to the session log, so the receipt
can only count what the log holds.

## Privacy and security

- **Reads only local logs:** `~/.claude/projects` for Claude Code, and
  `~/.codex/sessions` and `~/.codex/archived_sessions` for Codex.
- **Posts only to the pull request's own repository**, through your own `gh`
  login. There is no AOSplane server, and no telemetry.
- **Redacts the comment.** Tokens, keys and passwords in commands are replaced.
  The repository folder shows as `.` and your home folder as `~`. Edited file
  paths are redacted too.
- **Verifies its binary.** The binary comes from the GitHub release for the
  plugin's version. The launcher checks it against the release's
  `checksums.txt`, and with `gh` 2.49 or later also runs
  `gh attestation verify`, which checks that this repository's release
  workflow built it. If a check fails, nothing is installed. A binary built
  from source with Go skips both checks.

## Configuration

| Variable | Effect |
|---|---|
| `AOSPLANE_RECEIPT=off` | Turns the plugin off. `0` and `false` work too. Comments already posted stay. |
| `AOSPLANE_RECEIPT_BIN` | Runs this binary instead of the downloaded one. |
| `CLAUDE_CONFIG_DIR` | Where Claude Code keeps its logs. Default `~/.claude`. |
| `CODEX_HOME` | Where Codex keeps its logs. Default `~/.codex`. |
| `XDG_CACHE_HOME` | Where the binary is cached. Default `~/.cache`. |

## Troubleshooting

**No comment appears.** Run `aosplane-receipt post` in the repository. It says
why, for example: no pull request for the branch, no GitHub push remote, the
pull request is closed, or no agent activity on the branch.

**The hook ran but nothing happened.** Read `hook.log` in the hook's state
folder (see [Files it keeps](#files-it-keeps)). The first install's log is
`install.log`, next to the binary.

**Codex never posts.** Trust the hook in `/hooks`, again after each update.

**A source change does not show.** The binary is cached by version. Delete
`~/.cache/aosplane-receipt/<version>` or set `AOSPLANE_RECEIPT_BIN`.

## Files it keeps

- **Binary:** `~/.cache/aosplane-receipt/<version>/`, or under
  `$XDG_CACHE_HOME`, with `install.log`.
- **Hook state and `hook.log`:** `~/Library/Caches/aosplane-receipt` on macOS,
  `~/.cache/aosplane-receipt` on Linux, `%LocalAppData%\aosplane-receipt` on
  Windows.

## Uninstall

Claude Code:

```text
/plugin uninstall aosplane-pr-receipt@aosplane
/plugin marketplace remove aosplane
```

Codex:

```bash
codex plugin remove aosplane-pr-receipt@aosplane
codex plugin marketplace remove aosplane
```

Then delete the folders in [Files it keeps](#files-it-keeps). Comments already
posted stay on their pull requests.

## Build from source

```bash
go install github.com/aosplane-hq/aosplane-receipt/cmd/aosplane-receipt@latest
go test ./...
```

## Contributing

Issues and pull requests are welcome. This repository is published
automatically from AOSplane's source repository: accepted changes are applied
there, keep your authorship, and come back here with the next export.

## License

MIT. See [LICENSE](LICENSE). Made by [AOSplane](https://aosplane.io).
