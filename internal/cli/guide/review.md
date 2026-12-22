# crc review

Review a PR and write everything to `crc` as you go. The user reads the result
on the crc web page, not in chat. Run bare `crc` to see the queue; every
command prints the next one.

This is a review session. Never commit, push, edit the PR branch, approve,
request changes, or merge.

The hunt list is `~/.claude/skills/pr-reviewer/references/review-checklist.md`.
Read it; don't restate it.

## Scope

Read the user's opening message for scope: "ACs only", "edge cases",
"ignore CI", "read the ticket". Narrow the review to it.

## 1. Register

```
crc add <pr-url>
crc run start <round> --kind review --model <your model>
```

`crc add` prints the round id. Keep the round id and the run id.

## 2. Understand the PR

- `gh-axi pr view <n>`, the diff, base branch, CI checks, and every existing
  review thread with its resolution.
- Fetch the head locally (`git fetch origin pull/<n>/head:pr-<n>`) when a file
  needs reading in full. Don't check it out over the user's working tree.
- Read the Jira ticket and its comment thread through the atlassian skill.
  Product answers in the comments often change the ACs.

## 3. Check the ticket and the PR's claims

- Build an AC table: AC, met / partly / no, evidence.
- Check prerequisite tickets and merge order, and that the base branch matches
  the ticket's fix version.
- Collect every claim from the PR body, commit messages and added comments.
  Mark each confirmed, wrong or overstated.

Write the summary to a scratch file as plain text: what the PR does with one
concrete before/after example, the AC table, the claims check. Then:

```
crc round summary <round> --file <path>
```

An unmet AC, a PR that ships before its prerequisite, and a wrong claim are
each a finding too.

## 4. Review the code

Apply the checklist in full. Use ripwire for call sites and blast radius, dbq
for real rows. Delegate bulky lookups to `searcher`.

Record each finding the moment you have it, one call per finding:

```
crc finding add <run> --severity blocker|should-fix|nit|question \
  --claim "<one sentence: what is wrong>" \
  --evidence "<why it is true: code path, test output, AC reference>" \
  [--file <path> --line <n> --line-end <n> --snippet "<code>" --suggestion "<fix>"]
```

- `--file` and `--line` must sit inside the diff. Leave them off for a
  PR-level finding.
- The claim is one sentence a teammate could read as a review comment.
- Never record a claim you haven't checked. Unsure goes in as `question`.

Then `crc run finish <run>`.

## 5. Adversarial pass

```
crc run start <round> --kind adversarial --model opus
```

Hand the round to a judge on a different model than yours. Use the
`finding-judge` agent when it is listed. Otherwise spawn a general-purpose
subagent on opus and open its prompt with: "Run `crc guide judge` and follow
it exactly."

Give it the round id, the adversarial run id, the PR number and repo, the
local path to the code at the PR head, and the ticket's ACs and scope list so
it doesn't flag work the ticket asked for. Do not give it your reasoning. It
judges every finding and may add its own.

When it returns, `crc finding list <round>`.

## 6. Prove what's left

A finding the judge added arrives `pending`: nobody has ruled on it. Check it
yourself against the code and the ticket, then rule on it.

Every finding still `uncertain` gets evidence: a throwaway test in a leased
worktree, a dbq query, or an API call. Delete the throwaway afterwards. Then
settle it:

```
crc finding judge <id> --confirmed|--refuted --reason "<what the proof showed>" --by reviewer
```

Leave it `uncertain` only when it can't be shown, and say why in the reason.

Then `crc run finish <adversarial-run>`. That moves the PR to deciding.

## 7. Hand over

Tell the user in three lines: counts by ruling, the proposed verdict (request
changes if a confirmed blocker or should-fix stands, otherwise approve), and
the link `http://127.0.0.1:7777/round/<round>`. The page needs `crc serve`
running; say so if nothing answers on that port.

## 8. Draft comments (when the user has decided)

The user marks each finding keep or drop on the page, then comes back.

```
crc round export <round>
```

It prints the verdict and the kept findings. If it reports undecided findings,
tell the user and stop. Draft one inline comment per kept finding, short from
the start: a label from
`~/.claude/skills/pr-reviewer/references/conventional-comments.md`, one or two
sentences on the problem, the fix. No preamble, no restating the code. A
finding with no file, or a line outside the diff, goes in the review body.
Show the whole draft in chat.

## 9. Post (only on "post")

Stage the pending review with pr-reviewer's Phase 2 rules
(`~/.claude/skills/pr-reviewer/SKILL.md`), on the head SHA the export printed.
Read it back (`gh api .../reviews/<id>/comments`) and check the comment count
matches the draft. Then:

```
crc round staged <round> --review-url <url>
```

Print the review URL. The user submits it. If the user says "discard", delete
the pending review and confirm it's gone.

## Re-review

`crc add` on a PR with new commits opens the next round on its own. It prints
`prior_head_sha` and the findings the user kept last round, carried into this
one.

- Diff from `prior_head_sha` to the new head.
- Check each carried finding against that diff and record what you found:

```
crc finding resolve <id> --fixed|--not-fixed|--partly --note "<what the new commits show, with file:line>"
```

- Review only the new changes with steps 4 to 7. The judge rules on new
  findings; carried ones already had their ruling.
- A stale pending review must be deleted before staging a new one.
