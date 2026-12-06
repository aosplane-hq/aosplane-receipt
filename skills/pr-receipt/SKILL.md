---
name: pr-receipt
description: >-
  Posts or updates the AOSplane PR Receipt: one comment on the current
  branch's GitHub pull request with the estimated API cost, tokens, models and
  what the coding agent did, read from local Claude Code and Codex session
  logs. Use when the user asks to "post the PR receipt", "update the cost
  comment", "how much did this PR cost", "what did the agent spend on this
  branch", or wants to preview the receipt without posting it.
---

# PR Receipt

Run the `aosplane-receipt` launcher that ships with this plugin. It builds or
downloads the binary on first use, which can take a few seconds.

Find the launcher:

- Claude Code: `"${CLAUDE_PLUGIN_ROOT}/bin/aosplane-receipt"`
- Codex: `bin/aosplane-receipt` in the plugin root. The plugin root is two
  folders above this `SKILL.md` (`<plugin root>/skills/pr-receipt/SKILL.md`),
  so the launcher is `../../bin/aosplane-receipt` from this file's folder.

Run it from the repository the user is working in, or pass `--cwd <repo>`.

1. To post or update the comment, run `sh <launcher> post`. Give the user
   the comment URL it prints and the total estimated cost.
2. To show the receipt without posting, for "how much did this cost" or when
   the user says not to post, run `sh <launcher> preview`. Show the user the
   Markdown it prints. Add `--branch <name>` for another branch.

If `post` says the branch has no pull request, offer `preview` instead. Do
not open a pull request unless the user asks. If a command fails, pass on its
message; when `gh` is not logged in, the user runs `gh auth login`.

The cost is an estimate at public API list prices. On a ChatGPT plan it is the
API-price equivalent, not what the user paid. Say so when you report it.
