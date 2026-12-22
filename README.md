# crc: code review companion

crc tracks the pull requests you review. An AI coding session does the review
and writes its findings to crc. A second model tries to refute each finding.
You read what survived on one page, keep or drop each finding, and submit the
review to GitHub.

It runs on your machine: one Go binary, a SQLite file, and a web page on
localhost.

## What it looks like

The queue. Paste a pull request URL to start a review.

![The queue page with one pull request in review](docs/screenshots/queue.png)

A round. Each finding shows its code, the evidence, a suggested fix and the
judge's ruling. Keep or Drop decides what goes to GitHub.

![A round page with a proposed verdict and four judged findings](docs/screenshots/round.png)

The summary: what the PR does, and each acceptance criterion with evidence.

![The summary of a round, with an acceptance criteria table](docs/screenshots/summary.png)

The submit page. Kept findings become draft comments you can edit.

![The submit page with a verdict, a review body and one inline comment](docs/screenshots/submit.png)

Settings: repositories, review skill, model, and the shell commands that open
and close a session.

![The settings page](docs/screenshots/settings.png)

## How a review goes

1. You paste a pull request URL into the queue page.
2. crc opens a terminal session in that repository's folder and starts a
   review there.
3. The session reviews the PR and records a summary and findings with the
   `crc` CLI. The page fills in as it works.
4. A judge on a different model rules on each finding: confirmed, refuted or
   uncertain.
5. You press Keep or Drop on each finding. crc proposes a verdict: request
   changes when a blocker or should-fix finding stands, approve otherwise.
6. You open the submit page, edit the drafted comments, and submit. The review
   is published on GitHub with your verdict.
7. When the author pushes, the PR moves to "re-review needed". The next round
   carries your kept findings forward and checks whether each one was fixed.
8. You archive the PR when you are done with it. That closes its terminal tab.

## Requirements

- Go 1.27 or later, to build.
- [`gh`](https://cli.github.com), signed in. crc reads PRs and submits reviews
  through it.
- `git`.
- A coding agent you can start from a shell command, and a terminal you can
  open tabs in from a shell command. The defaults use Claude Code and Rex.
  Both are settings.

## Install

```
go install ./cmd/crc
```

Put `$(go env GOPATH)/bin` on your `PATH`. The sessions crc starts call `crc`
by name.

## Set up

```
crc serve
```

Open http://127.0.0.1:7777 and go to Settings.

**Repositories.** Add the folder of each repository you review. crc reads the
GitHub repository from the folder's `origin` remote. A PR from a repository
that isn't listed can't be dispatched.

**Review skill.** Each repository can map a review skill, picked from the
skills in its `.claude/skills` folder or your global ones. The mapped skill
wins. With none mapped, the fallback skill applies. With no fallback, the
session follows crc's built-in guide alone.

**Review model.** The default model for a review, picked from a list you can
edit. The Add box and the Start review button can override it per dispatch.

**Dispatch command.** A shell command that opens a terminal session for a
review, then returns. The default:

```
rex window new "crc-$CRC_REPO-$CRC_NUMBER" -c "$CRC_DIR" --focus=false -- claude ${CRC_MODEL:+--model "$CRC_MODEL"} "$CRC_PROMPT"
```

Swap in your own terminal and agent. Any command works, as long as it starts
the agent in `$CRC_DIR` with `$CRC_PROMPT` and returns.

**Session check command.** A shell command that exits 0 when the PR's session is
already open. crc runs it before a dispatch, so asking for the same review
twice starts one session. Leave it empty to dispatch every time.

**Cleanup command.** A shell command that closes that session when you archive
the PR. Leave it empty to leave sessions alone.

Both commands get the PR as environment variables:

| Variable | Value |
|---|---|
| `CRC_URL` | the pull request URL |
| `CRC_OWNER`, `CRC_REPO`, `CRC_NUMBER` | its parts |
| `CRC_DIR` | the repository folder (dispatch only) |
| `CRC_PROMPT` | what to tell the session (dispatch only) |
| `CRC_MODEL` | the chosen model, empty for the agent's default (dispatch only) |

## The CLI

The CLI is how a session talks to crc. Output is
[TOON](https://github.com/toon-format/toon) on stdout, and every command
prints the next command worth running.

```
crc                       the queue
crc add <pr-url>          track a PR, or open a new round after a push
crc run start|finish      mark a review or adversarial pass
crc finding add           record a finding
crc finding judge         rule on a finding
crc finding resolve       say whether a carried finding was fixed
crc round view <round>    a round's runs and findings
crc round summary         store the round's summary
crc round export          the kept findings and the verdict
crc sync                  check GitHub for pushes, merges and reviews
crc guide review|judge    the instructions a session follows
crc serve                 the web page
```

`crc <command> --help` lists a command's flags.

The review instructions ship inside the binary. A session needs no installed
skill: it runs `crc guide review` and follows it. The guide names no tools
beyond `crc`, `git` and `gh`. It tells the session to find what the
environment offers, with the project's own skills and instructions first.

## What crc sends to GitHub

Nothing, until you press Submit on the submit page. That publishes one review:
your verdict, the review body, and one inline comment per kept finding. crc
never merges, and never posts a finding you didn't keep.

`crc serve` asks GitHub about tracked PRs every five minutes. An author push
moves a PR to "re-review needed". A merge or close moves it to "done".

## Data

Everything lives in `~/.local/share/crc/crc.db`. Set `CRC_DB` to use another
file.

The web page listens on `127.0.0.1` only and has no login. Its write
endpoints can run your dispatch command, so they accept requests only from the
page itself on a loopback address. Don't expose the port.

## Develop

```
go test ./...
go vet ./...
```

```
cmd/crc           entry point
internal/store    schema and queries
internal/cli      commands, TOON output, the embedded guides
internal/gh       GitHub through the gh CLI
internal/web      handlers, templates, vendored htmx and Tailwind
```

## License

MIT. See [LICENSE](LICENSE).
