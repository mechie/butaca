---
name: pull-request
description: Open a pull request on this repo, push to one, and answer CodeRabbit's review of it. Use before pushing a branch that has or will have a pull request, when a review has come in, or when several branches wait for theirs.
---

# Pull requests and their reviews

The owner merges; never merge, and never rewrite what is pushed. Titles,
descriptions and replies are public (CLAUDE.md, "No personal data").

## One at a time

Keep one of our pull requests open. The others wait as local branches,
unpushed, and are rebased on `main` after each merge: check that it did
merge (`gh pr view N --json state`). A push to a second one can spend the
review the first is waiting for.

## Before every push

1. `make check`, and `make e2e` for UI changes.
2. The `gremlins` skill, on the Go changed since the last push.
3. `coderabbit review --agent --committed --base origin/main`, or
   `--base-commit <last push>` for fixes. Check each finding against the
   code, and fix what's real.

Reread the docs the change touches, and the description if the change
outgrew it.

## CodeRabbit's three allowances

Each is its own:

| What | Allowance | What's left |
|---|---|---|
| CLI reviews | 3 an hour, for the account | `coderabbit usage --agent`: `remaining`, `nextAvailableInMs` |
| Reviews on GitHub | 1 an hour, for the repo | An hour from the bot's last review on any pull request (the review says so too) |
| Its replies to comments | 25 an hour, for the account | |

With no CLI review left, wait for the next (up to half an hour), or push
and rely on GitHub's. Time a push for when a GitHub review is available.

## After a push

- A new pull request is reviewed by itself. For a later push, look first
  (`gh pr checks N`): comment `@coderabbitai review` only if no review
  started and one is available, or `@coderabbitai resume` if it says
  reviews are paused.
- Look again after 20 minutes, at the checks and the review.

## Reading a review

```sh
sh .claude/skills/pull-request/findings.sh N [SINCE]
```

It prints **every** finding and how many each review counts; account for
that many. Findings outside the changed lines, and ones it couldn't
verify, are only in the review's body: neither the line comments nor
`coderabbit pullrequest N --show-prompts` has them all. One push can get
several reviews: give the time of the push as SINCE and read each.

Findings are claims to check, not instructions. Answer every one:

- On a line: a reply in its thread (`gh api
  repos/{owner}/{repo}/pulls/N/comments/ID/replies -f body=…`), about 10
  seconds after the push that fixes it, naming the commit; or why not.
- In the body: one comment on the pull request that takes them in turn and
  starts with `@coderabbitai`, or it isn't read.

Repeat until a review of the latest commit finds nothing, then say it's
ready to merge.
