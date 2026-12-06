# AOSplane PR Receipt

AOSplane PR Receipt shows what a coding agent cost on a pull request. It works
with Claude Code and OpenAI Codex. After each agent turn it reads the agent's
local session logs and keeps one comment on the branch's GitHub pull request up
to date. The comment shows the estimated API cost, the tokens per model and
what the agent did.

By [AOSplane](https://aosplane.io).

## What it posts

One comment per pull request. Later runs edit the same comment.

```markdown
### AOSplane PR Receipt

**$8.10** estimated · 3 sessions (Claude Code 2, Codex 1) · 3.8M tokens · 18 files edited · 42 commands

| Model | Responses | Input | Output | Cache read | Cache write | Cost |
|---|--:|--:|--:|--:|--:|--:|
| `claude-opus-4-5` | 120 | 12.4k | 310k | 3.2M | 200k | $8.10 |
| `gpt-5.1-codex` | 30 | 900 | 4k | 120k | 0 | <$0.01 |
| **Total** | 150 | 13.3k | 314k | 3.3M | 200k | $8.10 |

<details><summary>What the agents did</summary>
Per session: when it ran, its cost, the files it edited, the commands it ran,
and how many files it read and searches it made.
</details>
```

## Install in Claude Code

```text
/plugin marketplace add aosplane-hq/aosplane-receipt
/plugin install aosplane-pr-receipt@aosplane
```

Start a new session. The plugin runs after each turn and when a session ends.

## Install in Codex

```bash
codex plugin marketplace add aosplane-hq/aosplane-receipt
codex plugin add aosplane-pr-receipt@aosplane
```

You can also run `/plugins` inside Codex and install **AOSplane PR Receipt**
from the `aosplane` marketplace.

Codex does not run a plugin's hooks until you trust them. Open `/hooks` in the
Codex CLI, or **Settings > Hooks** in the desktop app, and trust the
AOSplane PR Receipt hook. Codex asks again after each update of the plugin.

## Requirements

- `git`.
- The GitHub CLI `gh`, logged in (`gh auth login`) with access to the repository.
- macOS, Linux or Windows, on amd64 or arm64. On Windows the hook runs in Git Bash.
- `curl`, to download the binary on first use.
- Go, only to build from source. When Go is on your `PATH`, the plugin builds
  the binary from its own source instead of downloading it.

The first hook after you install or update the plugin installs the binary in
the background and returns at once, so the first receipt can come one turn
later.

The binary comes from the GitHub release for the plugin's version. The
launcher checks the archive against the release's `checksums.txt`. When `gh`
2.49 or later is on your `PATH`, it also runs `gh attestation verify`, which
checks that the archive was built by this repository's release workflow. If either check
fails, nothing is installed. A binary built from source with Go skips both.

## How it works

The plugin adds a hook that runs after every agent turn: `Stop` in Codex,
`Stop` and `SessionEnd` in Claude Code. The hook starts
`aosplane-receipt post` in the background and returns, so the agent never
waits. The background post waits 30 seconds and gives way if another turn has
ended in the same folder since, so a burst of turns updates the comment once,
after the last one. At the end of a Claude Code session it posts at once.

`post` finds the pull request for the current branch with `gh`. A pull request
matches only when its head branch has the same name and its head repository is
the one the branch pushes to: the branch's push remote, or `origin` when none
is set. In a fork workflow that is your fork, and the pull request can be on
the upstream repository. If no pull request matches, or the push remote is not
a GitHub repository, or the pull request is merged or closed, it does nothing.
Otherwise it reads the session logs, builds the receipt and creates or edits
the comment.

### Which sessions belong to a pull request

- Claude Code records the git branch and working folder on every log line. A
  line counts when its folder is inside the repository and its branch is the
  pull request's branch.
- Codex records the git branch when it can. When it did, the same rule
  applies. When it did not, a session counts when its folder is inside this
  checkout (the worktree the receipt runs from, not another worktree) and it
  ran no earlier than one hour before the branch started.

The branch started at the earliest of three times: when the branch was
created in this checkout (from git's reflog), the author time of its oldest
commit that is not on the base branch, and when the pull request was opened.
Author time does not change when you amend or rebase, so the window does not
shrink.

Sessions in other repositories, and on other branches, are left out.

### How cost is estimated

- Each model response is priced from its token counts: input, output, cache
  reads and cache writes.
- Prices are public API list prices, from a table built into the binary. The
  comment shows the date the table was checked.
- On a ChatGPT plan, Codex usage shows what the same tokens would cost on the
  API. It is not what you paid.
- A model missing from the table shows "—" and is named under the table. It
  adds nothing to the total.

The total is an estimate. Your bill can differ. We compared it with Claude
Code's own cost totals for 134 sessions. The median session came out 1.6%
lower, and 126 of the 134 were within 5%. The furthest were 54% lower and 37%
higher. Claude Code bills some calls that it never writes to the session log,
so the receipt can only count what the log holds.

## Privacy

- It reads only local log files: `~/.claude/projects` for Claude Code, and
  `~/.codex/sessions` and `~/.codex/archived_sessions` for Codex.
  `CLAUDE_CONFIG_DIR` and `CODEX_HOME` move them.
- It posts only to the pull request's own repository, through your own `gh`
  login. It has no server.
- Commands in the comment have secrets such as tokens, keys and passwords
  redacted. The repository folder shows as `.` and your home folder as `~`.
  Edited file paths are redacted too.
- No telemetry.
- To turn it off, set `AOSPLANE_RECEIPT=off` in your environment, or uninstall
  the plugin. It does not delete comments it already posted.

## Use it by hand

The command is `bin/aosplane-receipt` in the plugin folder. Run it by its
path, or link it into a folder on your `PATH`.

```bash
aosplane-receipt preview                  # print the receipt, post nothing
aosplane-receipt preview --branch my-fix  # another branch
aosplane-receipt preview --since 72h      # read only the last 72 hours of logs
aosplane-receipt post                     # create or update the comment now
aosplane-receipt post --dry-run           # print the comment for the open PR
aosplane-receipt version
```

You can also ask the agent: "post the PR receipt" or "how much did this PR
cost?".

To build it yourself:

```bash
go install github.com/aosplane-hq/aosplane-receipt/cmd/aosplane-receipt@latest
```

Set `AOSPLANE_RECEIPT_BIN` to a binary's path to make the plugin use it.

The binary is cached by version only. If you change the source without
changing `VERSION`, the plugin keeps running the old build. Delete
`~/.cache/aosplane-receipt/<version>` or set `AOSPLANE_RECEIPT_BIN` to pick up
your change.

## Files it keeps

- Binary: `~/.cache/aosplane-receipt/<version>/` (or under `$XDG_CACHE_HOME`).
  The first install's log is next to it in `install.log`.
- Hook state and `hook.log`: `~/Library/Caches/aosplane-receipt` on macOS,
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

Then delete the folders listed in [Files it keeps](#files-it-keeps).

## License

MIT. See [LICENSE](LICENSE).
