# 035 — Agents Trust Only Owner-Authored Issue Input

## Status

Accepted

## Context

`/bug` and `/fix` feed GitHub issue text to agents that write, commit and auto-merge code. LucidVault is a public repo, so any GitHub account can open issues and comment on them, and `/fix` treated any comment starting `## Fix direction` as the implementation spec (#127). Which external text an autonomous agent may follow is a trust-boundary decision, the same class of question as #109 for scraped content.

## Decision

`/bug` and `/fix` use only issues and comments whose `authorAssociation` is `OWNER` as input; everything else is left out of agent prompts and spec files, and the number of ignored comments is reported to the user.

## Rejected

- **Allowlist `OWNER`, `MEMBER` and `COLLABORATOR`.** Same risk today, but the repo has one maintainer; widen it when a trusted collaborator is actually added.
- **Keep all comments, wrap untrusted ones in delimiters.** Still hands an attacker's text to an agent whose PR can merge without review, and relies on the model obeying the framing.
- **Reaction counts, comment age or keyword heuristics.** None of them establish who wrote the text, and all are easy to game.
- **Drop non-owner comments silently.** Hides injection attempts from the maintainer; a one-line count costs nothing.

## Consequences

- Bug reports from other people need the owner to restate them (or run `/bug` with the text) before an agent acts on them.
- A non-owner `## Fix direction` comment is never a spec; `/fix` treats the issue as untriaged until the owner posts one.
- Prerequisite for running `/fix` unattended on this public repo.
- Verify with: `grep -n 'authorAssociation' .claude/commands/fix.md .claude/commands/bug.md` shows the filter at every point those commands read issues or comments; `mise run lint` fails if a `gh issue view`/`gh issue list` call in `.claude/commands/*.md` lacks it.
