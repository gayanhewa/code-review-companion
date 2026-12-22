# crc review

Review a pull request and write everything to `crc` as you go. The user reads
the result on the crc web page, not in chat. Run bare `crc` to see the queue;
every command prints the next one.

This is a review session. Never commit, push, edit the PR branch, approve,
request changes, or merge.

This guide names no tools beyond `crc`, `git` and `gh`. Every environment is
different. Step 1 is finding out what this one gives you.

## Scope

Read the user's opening message for scope: "ACs only", "edge cases", "ignore
CI", "read the ticket". Narrow the review to it.

## 1. Find your tools

Look before you assume. Check, in this order:

- The skills and agents listed in your session. Read the description of any
  that touches pull requests, an issue tracker, code search, databases,
  running the app, tests, worktrees, or recording.
- The project's own instructions: CLAUDE.md, AGENTS.md, README, CONTRIBUTING,
  the Makefile or package scripts, the CI workflow. They say how this project
  builds, tests and runs.
- Connected services and the CLIs on PATH.

Then match what you found to what a review needs:

| Need | Fallback when nothing better exists |
|---|---|
| Read the PR, its diff, checks and review threads | `gh` |
| Read the linked ticket and its comments | none: ask the user for the acceptance criteria |
| Find callers and trace code | search and read |
| Look at real data | none: mark data claims unchecked |
| Build and run the tests | the project's documented commands |
| Run the app | the project's documented commands |
| An isolated checkout of the PR head | a git worktree in a temp directory |
| A second model for the judge | a subagent on a different model than yours |

What the project defines wins over what is global: a skill, agent or
instruction that lives in the repository beats a user-wide one for the same
job. If your opening prompt names a review skill, use it for how to review,
and use this guide for recording the review in crc.

Prefer a skill over a documented project command, and either over improvising.
When the environment's rules prescribe a tool for a job, use that tool. When a
need has no tool, don't guess: the summary says what was not checked and why.

## 2. Register

```
crc add <pr-url>
crc run start <round> --kind review --model <your model>
```

`crc add` prints the round id. Keep the round id and the run id. If it prints
carried findings, this is a re-review: see the last section.

## 3. Understand the PR

- Read the description, the diff, the base branch, the CI checks, and every
  existing review thread with its resolution.
- Read the linked ticket and its whole comment thread. Answers in the comments
  often change the acceptance criteria.
- Find a local checkout of the repository. Fetch the PR head into its own ref
  (`git fetch origin pull/<n>/head:pr-<n>`) so files can be read in full.
  Never check it out over someone's working tree. Use an isolated checkout
  when you need the files on disk.

## 4. Check the ticket and the PR's claims

- Build an AC table: AC, met / partly / no, evidence.
- Check prerequisite tickets and merge order, and that the base branch is the
  one the ticket's release targets.
- Collect every claim from the PR body, commit messages and added comments.
  Mark each confirmed, wrong or overstated. A wrong claim is a finding even
  when the code is correct.

Write the summary to a scratch file as Markdown: what the PR does with one
concrete before/after example, the AC table, the claims check, the tools you
used, and what was not checked. The page renders it, so use `##` headings, a
real table for the ACs, bullets, backticks around every identifier, path and
value, and fenced blocks for code or output. Then:

```
crc round summary <round> --file <path>
```

Saving again replaces it. Save it again whenever a later step changes it.

## 5. Review the code

Read every changed file. For a non-trivial change, read the callers too. A
diff shows what changed, not what depends on it.

Hunt for:

- Correctness: off-by-one, wrong operator, inverted condition, missing return.
- Null and empty: null, empty collection, empty string, zero, negative.
- Security: injection, auth bypass, a missing authorisation check, secrets in
  code, unvalidated input reaching a query or a shell.
- Concurrency: shared mutable state, a missing transaction, a race between
  check and use, a transaction that now holds a lock for longer.
- Error handling: swallowed errors, an error path that returns success,
  cleanup that can throw and hide the original error.
- Accounting: when a loop sorts items into success and failure, find every way
  an item leaves the loop counted as neither.
- Performance: a query in a loop, rows fetched to be filtered in memory, an
  unbounded fetch, a new lookup with no index. Name the mechanism: round
  trips, rows moved, memory. "This might be slow" is not a finding.
- Breaking changes: a changed API shape or default, a migration with no way
  back.
- Prior art: find the sibling implementation of the same idea and compare the
  guard clauses.
- Deleted lines: a removed guard, measurement or test is a finding.
- Tests: for each new or changed test, name a change to the production code
  that would leave it green. If one exists, the test pins nothing. Report
  that change.
- Out of diff: a bug next to the change is in scope. It has no line to
  comment on, so record it without a file.

Before a finding goes in:

- Re-read the exact lines it cites, at the PR head, not from memory.
- A claim about framework or library behaviour is confirmed in the code, the
  project's pinned version, or the docs. Not recalled.
- Before calling something a regression, check the base branch behaves the
  way you assume. If the base is equally broken, say it predates the PR.
- Ask if it's a defect or a preference. A preference stated as a defect costs
  the author a round trip.

Record each finding the moment you have it, one call per finding:

```
crc finding add <run> --severity blocker|should-fix|nit|question \
  --claim "<one sentence: what is wrong>" \
  --evidence "<why it is true: code path, test output, AC reference>" \
  [--file <path> --line <n> --line-end <n> --snippet "<code>" --suggestion "<fix>"]
```

- `--file` and `--line` must sit inside the diff. Leave them off for a
  PR-level or out-of-diff finding.
- `--snippet` is the code at `--line` to `--line-end`, copied as is with its
  indentation. The page numbers its lines from `--line`.
- `--evidence` and `--suggestion` render as Markdown. Short paragraphs or
  bullets, backticks around identifiers and `file:line`, a fenced block for
  code, SQL or command output. A suggested code change goes in a fenced block.
- The claim is one sentence a teammate could read as a review comment.
- Never record a claim you haven't checked. Unsure goes in as `question`,
  with what you checked and what is still open.

Blocker is for data loss, a security hole, broken behaviour on a realistic
input, or a breaking change with no migration path. When in doubt, should-fix.

## 6. Verify by running

Do this when the acceptance criteria or the PR's claims describe behaviour
that running the code can show: an API response, a screen, command output, a
migration. Skip it for a refactor, a deletion, or docs, and say in the summary
that it was skipped and why.

- Use what step 1 found to build and start the PR head in an isolated
  checkout. Start the base branch too when a before-and-after comparison is
  the evidence.
- Exercise each AC the way a user or client would: the API call, the screen
  flow, the data it should leave behind.
- Make your own test data. Write only to rows you created. Delete them, stop
  what you started, and release the checkout when you finish.
- Build without hiding warnings. A new warning on a line the diff touched is
  a signal.
- Put each AC's result in the summary: pass, fail, or not checked, and how.
  A failure is a finding, with the request and the response as evidence.

If step 1 found no reliable way to run this project, don't invent an
environment. Write "not run" and the reason in the summary.

Then `crc run finish <run>`.

## 7. Adversarial pass

```
crc run start <round> --kind adversarial --model <the judge's model>
```

Hand the round to a judge on a different model than yours, the strongest one
you can reach. Use an agent built for judging crc findings when one is listed.
Otherwise spawn a subagent and open its prompt with: "Run `crc guide judge`
and follow it exactly."

Give it the round id, the adversarial run id, the PR number and repository,
how to read the code at the PR head, and the ticket's ACs and scope so it
doesn't flag work the ticket asked for. Do not give it your reasoning. It
judges every finding and may add its own.

When it returns, `crc finding list <round>`.

## 8. Prove what's left

A finding the judge added arrives `pending`: nobody has ruled on it. Check it
yourself against the code and the ticket, then rule on it.

Every finding still `uncertain` gets evidence: a throwaway test in an isolated
checkout, a data query, or a call to the running app. Delete the throwaway
afterwards. Then settle it:

```
crc finding judge <id> --confirmed|--refuted --reason "<what the proof showed>" --by reviewer
```

Leave it `uncertain` only when it can't be shown, and say why in the reason.

Then `crc run finish <adversarial-run>`. That moves the PR to deciding.

## 9. Hand over

Tell the user in three lines: counts by ruling, the proposed verdict (request
changes if a confirmed blocker or should-fix stands, otherwise approve), and
where to decide. `crc serve` prints the page's address; the round is at
`/round/<round>` on it.

## 10. Draft comments (when the user has decided)

The user marks each finding keep or drop on the page. They can submit the
review to GitHub from the page themselves, so do this step and the next only
when they come back and ask you to draft or post.

```
crc round export <round>
```

It prints the verdict and the kept findings. If it reports undecided findings,
tell the user and stop.

Draft one inline comment per kept finding. Open each with a label:

| Label | Use for |
|---|---|
| `issue (blocking)` | a defect that will cause a failure |
| `suggestion (blocking)` | works, but must change before merge |
| `suggestion (non-blocking)` | worth doing, the author's call |
| `question (blocking)` | an answer is needed to judge safety |
| `question (non-blocking)` | checking intent |
| `nit` | style, naming, formatting |

Then two or three sentences at most: what the problem is, what breaks or who
is affected, and the fix when it isn't obvious. Address the code, not the
person. No "obviously", "simply" or "just". Explain a term of art in one
clause the first time. A finding with no file, or a line outside the diff,
goes in the review body. Show the whole draft in chat.

## 11. Post (only when the user says to post)

Stage a pending review. A pending review is a draft: the author can't see it
until the user submits it. Leaving out `event` is what keeps it pending.

Write the request to a scratch file:

```json
{
  "commit_id": "<head_sha from the export>",
  "body": "<review body>",
  "comments": [
    { "path": "<file>", "line": 42, "side": "RIGHT", "body": "<comment>" }
  ]
}
```

Use `start_line` with `line` for a span of lines.

```
gh api --method POST -H "Accept: application/vnd.github+json" \
  /repos/<owner>/<repo>/pulls/<number>/reviews --input <file>
```

- Never send an `event` field, and never post a single comment through
  `/pulls/<n>/comments`. Both publish at once.
- A stale `commit_id` puts comments on the wrong lines. Use the exported one.
- If the call fails, show the error. Don't force it through another way.
- Read the review back (`.../reviews/<id>/comments`) and check the comment
  count matches the draft.

Then:

```
crc round staged <round> --review-url <html_url>
```

Print the review URL. The user submits it. If the user says to discard it,
delete the pending review and confirm it's gone.

## Re-review

`crc add` on a PR with new commits opens the next round on its own. It prints
`prior_head_sha` and the findings the user kept last round, carried into this
one.

- Diff from `prior_head_sha` to the new head.
- Check each carried finding against that diff and record what you found:

```
crc finding resolve <id> --fixed|--not-fixed|--partly --note "<what the new commits show, with file:line>"
```

- Review only the new changes with steps 5 to 9. The judge rules on new
  findings; carried ones already had their ruling.
- Delete a stale pending review before staging a new one.
