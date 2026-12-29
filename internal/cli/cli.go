package cli

import (
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"crc/internal/gh"
	"crc/internal/store"
	"crc/internal/web"
)

const version = "0.1.0"

var fetch = gh.Fetch

type app struct {
	out io.Writer
	st  *store.Store
}

type fail struct {
	code      int
	msg, help string
}

func (f fail) Error() string { return f.msg }

var commands = map[string]func(*app, []string) error{
	"add":           add,
	"run start":     runStart,
	"run finish":    runFinish,
	"finding add":   findingAdd,
	"finding list":  findingList,
	"finding view":  findingView,
	"round view":    roundView,
	"serve":         serve,
	"finding judge": findingJudge,
	"round summary": roundSummary,
	"round export":  roundExport,
	"round staged":  roundStaged,

	"finding resolve": findingResolve,
	"sync":            syncCmd,
	"guide":           guideCmd,
}

//go:embed guide/review.md
var reviewGuide string

//go:embed guide/judge.md
var judgeGuide string

// The instructions ship in the binary so a dispatched session needs no installed skill.
func guideCmd(a *app, args []string) error {
	fs := flags("guide review|judge")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	switch pos[0] {
	case "review":
		fmt.Fprint(a.out, reviewGuide)
	case "judge":
		fmt.Fprint(a.out, judgeGuide)
	default:
		return fail{2, "unknown guide " + pos[0], usageText(fs)}
	}
	return nil
}

var fetchState = gh.FetchState

// syncPRs moves tracked PRs on from what GitHub shows: closed or merged is done, a head
// the latest round has not seen needs a re-review, and a staged review the user has
// submitted is waiting on the author. It returns one line per PR that moved.
func syncPRs(st *store.Store) ([][]any, error) {
	q, err := st.Queue()
	if err != nil {
		return nil, err
	}
	var moved [][]any
	for _, row := range q {
		if row.PR.State == "done" {
			continue
		}
		s, err := fetchState(row.PR.URL)
		if err != nil {
			return moved, err
		}
		next := row.PR.State
		switch {
		// A review in progress stays put, so a merged or closed PR can still be reviewed.
		case s.Closed && row.PR.State != "reviewing" && row.PR.State != "deciding":
			next = "done"
		case s.Closed:
		case s.HeadSHA != row.HeadSHA:
			next = "re-review-needed"
		case s.Reviewed && row.PR.State == "staged":
			next = "waiting-on-author"
		}
		if next == row.PR.State {
			continue
		}
		if err := st.SetPRState(row.PR.ID, next); err != nil {
			return moved, err
		}
		moved = append(moved, []any{row.PR.ID, row.PR.Repo, row.PR.Number, row.PR.State, next})
	}
	return moved, nil
}

func syncCmd(a *app, args []string) error {
	if _, err := parse(flags("sync"), args, 0); err != nil {
		return err
	}
	moved, err := syncPRs(a.st)
	if err != nil {
		return err
	}
	if len(moved) == 0 {
		fmt.Fprintln(a.out, "moved: 0 PRs changed state on GitHub")
		return nil
	}
	table(a.out, "moved", []string{"id", "repo", "number", "from", "to"}, moved)
	help(a.out, "Run `crc add <pr-url>` on a PR that is re-review-needed to open its next round")
	return nil
}

func roundExport(a *app, args []string) error {
	fs := flags("round export <round>")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	roundID, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	r, p, err := a.st.Round(roundID)
	if err != nil {
		return err
	}
	all, err := a.st.Findings(roundID)
	if err != nil {
		return err
	}
	kept, undecided := store.Counts(all)
	obj(a.out, "round", "id", r.ID, "repo", p.Repo, "number", p.Number, "head_sha", r.HeadSHA,
		"verdict", store.Verdict(all, r.VerdictOverride), "kept", kept, "undecided", undecided)
	if kept == 0 {
		fmt.Fprintf(a.out, "findings: 0 kept findings in round %d\n", roundID)
	} else {
		var rows [][]any
		for _, f := range all {
			if f.Decision == "keep" {
				rows = append(rows, []any{f.ID, f.Severity, f.File, f.LineStart, f.LineEnd, f.Claim, f.Evidence, f.Suggestion})
			}
		}
		table(a.out, "findings", []string{"id", "severity", "file", "line_start", "line_end", "claim", "evidence", "suggestion"}, rows)
	}
	if undecided > 0 {
		help(a.out, fmt.Sprintf("%d findings are undecided and not exported. The user decides them on the round page", undecided))
	} else {
		help(a.out, fmt.Sprintf("Run `crc round staged %d --review-url <url>` once the pending review is staged", roundID))
	}
	return nil
}

func roundStaged(a *app, args []string) error {
	fs := flags("round staged <round> --review-url <url>")
	url := fs.String("review-url", "", "URL of the pending GitHub review (required)")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	roundID, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	if *url == "" {
		return fail{2, "--review-url is required", usageText(fs)}
	}
	if err := a.st.MarkStaged(roundID, *url); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "round: %d staged, PR is waiting for the user to submit the review\n", roundID)
	return nil
}

func findingJudge(a *app, args []string) error {
	fs := flags("finding judge <id> --confirmed|--refuted|--uncertain --reason <text> [--by <model>]")
	rulings := map[string]*bool{
		"confirmed": fs.Bool("confirmed", false, "the claim holds"),
		"refuted":   fs.Bool("refuted", false, "the claim is wrong"),
		"uncertain": fs.Bool("uncertain", false, "could not settle it either way"),
	}
	reason := fs.String("reason", "", "why, grounded in the code (required)")
	by := fs.String("by", "", "model that judged")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	fid, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	ruling := ""
	for name, set := range rulings {
		if *set && ruling != "" {
			return fail{2, "pass exactly one of --confirmed, --refuted, --uncertain", usageText(fs)}
		}
		if *set {
			ruling = name
		}
	}
	if ruling == "" || *reason == "" {
		return fail{2, "one of --confirmed, --refuted, --uncertain and --reason are required", usageText(fs)}
	}
	f, err := a.st.JudgeFinding(fid, ruling, *reason, *by)
	if err != nil {
		return err
	}
	obj(a.out, "finding", "id", f.ID, "round", f.RoundID, "severity", f.Severity, "ruling", f.Ruling)
	return nil
}

func roundSummary(a *app, args []string) error {
	fs := flags("round summary <round> --file <path>")
	path := fs.String("file", "", "text file holding the summary (required)")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	roundID, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	if *path == "" {
		return fail{2, "--file is required", usageText(fs)}
	}
	text, err := os.ReadFile(*path)
	if err != nil {
		return fmt.Errorf("cannot read %s", *path)
	}
	if err := a.st.SetSummary(roundID, strings.TrimSpace(string(text))); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "round: %d summary saved (%d chars)\n", roundID, len(strings.TrimSpace(string(text))))
	return nil
}

func serve(a *app, args []string) error {
	fs := flags("serve [--addr <host:port>]")
	addr := fs.String("addr", "127.0.0.1:7777", "address to listen on")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	go func() {
		for ; ; time.Sleep(5 * time.Minute) {
			if _, err := syncPRs(a.st); err != nil {
				fmt.Fprintln(os.Stderr, "sync:", err)
			}
		}
	}()
	fmt.Fprintf(a.out, "serving: http://%s\n", *addr)
	return http.ListenAndServe(*addr, web.Handler(a.st))
}

func commandList() string {
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	slices.Sort(names)
	return "help: commands: " + strings.Join(names, ", ") + ". Run `crc <command> --help` for flags"
}

func Main(args []string, out io.Writer) int {
	if len(args) == 1 && (args[0] == "-v" || args[0] == "-V" || args[0] == "--version") {
		fmt.Fprintln(out, version)
		return 0
	}
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(out, commandList())
		return 0
	}
	st, err := store.Open(store.DefaultPath())
	if err != nil {
		fmt.Fprintln(out, "error: cannot open the crc database:", err)
		return 1
	}
	defer st.Close()

	err = (&app{out, st}).dispatch(args)
	var f fail
	switch {
	case err == nil:
		return 0
	case errors.As(err, &f):
		if f.msg != "" {
			fmt.Fprintln(out, "error:", f.msg)
		}
		fmt.Fprintln(out, f.help)
		return f.code
	case errors.Is(err, store.ErrNotFound):
		fmt.Fprintln(out, "error:", err)
		fmt.Fprintln(out, "help: Run `crc` to list PRs and their rounds")
		return 1
	}
	fmt.Fprintln(out, "error:", err)
	return 1
}

func (a *app) dispatch(args []string) error {
	if len(args) == 0 {
		return home(a)
	}
	if len(args) > 1 {
		if c, ok := commands[args[0]+" "+args[1]]; ok {
			return c(a, args[2:])
		}
	}
	if c, ok := commands[args[0]]; ok {
		return c(a, args[1:])
	}
	return fail{2, "unknown command " + strings.Join(args[:min(len(args), 2)], " "), commandList()}
}

func flags(usage string) *flag.FlagSet {
	fs := flag.NewFlagSet(usage, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func usageText(fs *flag.FlagSet) string {
	var b strings.Builder
	fmt.Fprintf(&b, "usage: crc %s", fs.Name())
	fs.VisitAll(func(f *flag.Flag) { fmt.Fprintf(&b, "\n  --%s  %s", f.Name, f.Usage) })
	return b.String()
}

// parse takes npos leading positionals, then flags. Unknown flags and stray arguments fail.
func parse(fs *flag.FlagSet, args []string, npos int) ([]string, error) {
	var pos []string
	for len(pos) < npos && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		pos, args = append(pos, args[0]), args[1:]
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, fail{0, "", usageText(fs)}
		}
		return nil, fail{2, err.Error(), usageText(fs)}
	}
	if len(pos) < npos {
		return nil, fail{2, "missing argument", usageText(fs)}
	}
	if fs.NArg() > 0 {
		return nil, fail{2, "unexpected argument " + fs.Arg(0), usageText(fs)}
	}
	return pos, nil
}

func id(fs *flag.FlagSet, s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fail{2, fmt.Sprintf("%q is not an id", s), usageText(fs)}
	}
	return n, nil
}

func oneOf(fs *flag.FlagSet, name, v string, allowed ...string) error {
	if !slices.Contains(allowed, v) {
		return fail{2, fmt.Sprintf("--%s must be one of %s", name, strings.Join(allowed, ", ")), usageText(fs)}
	}
	return nil
}

func home(a *app) error {
	bin, _ := os.Executable()
	if h, err := os.UserHomeDir(); err == nil && strings.HasPrefix(bin, h) {
		bin = "~" + strings.TrimPrefix(bin, h)
	}
	fmt.Fprintf(a.out, "bin: %s\n", bin)
	fmt.Fprintln(a.out, "description: Track PR reviews, their findings and verdicts")
	q, err := a.st.Queue()
	if err != nil {
		return err
	}
	if len(q) == 0 {
		fmt.Fprintln(a.out, "prs: 0 PRs tracked")
		help(a.out, "Run `crc add <pr-url>` to start a review")
		return nil
	}
	rows := make([][]any, len(q))
	for i, r := range q {
		rows[i] = []any{r.PR.ID, r.PR.Repo, r.PR.Number, r.PR.Title, r.PR.State, r.RoundID, r.Findings}
	}
	table(a.out, "prs", []string{"id", "repo", "number", "title", "state", "round", "findings"}, rows)
	help(a.out,
		"Run `crc round view <round>` for a round's runs and findings",
		"Run `crc add <pr-url>` to start a review, or a new round after the author pushes")
	return nil
}

func add(a *app, args []string) error {
	fs := flags("add <pr-url>")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	p, err := fetch(pos[0])
	if err != nil {
		return err
	}
	pr, round, opened, err := a.st.AddPR(store.PR{Repo: p.Repo, Number: p.Number, URL: p.URL, Title: p.Title, Author: p.Author},
		p.HeadSHA, p.BaseSHA)
	if err != nil {
		return err
	}
	status := "existing (head unchanged, no-op)"
	if opened {
		status = "opened"
	}
	obj(a.out, "pr", "id", pr.ID, "repo", pr.Repo, "number", pr.Number, "title", pr.Title, "author", pr.Author, "state", pr.State)
	obj(a.out, "round", "id", round.ID, "n", round.N, "head_sha", round.HeadSHA, "base_sha", round.BaseSHA, "status", status)
	// The web page opens a re-review round before its session starts, so an unreviewed round counts as new.
	runs, err := a.st.Runs(round.ID)
	if err != nil {
		return err
	}
	if round.N > 1 && len(runs) == 0 {
		return printCarried(a, round)
	}
	if opened {
		help(a.out, fmt.Sprintf("Run `crc run start %d --kind review` to begin the review run", round.ID))
	} else {
		help(a.out, fmt.Sprintf("Run `crc round view %d` to see its runs and findings", round.ID))
	}
	return nil
}

func printCarried(a *app, round store.Round) error {
	rounds, err := a.st.Rounds(round.PRID)
	if err != nil {
		return err
	}
	all, err := a.st.Findings(round.ID)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "prior_head_sha: %s\n", rounds[len(rounds)-2].HeadSHA)
	if len(all) == 0 {
		fmt.Fprintln(a.out, "carried: 0 findings were kept last round")
	} else {
		rows := make([][]any, len(all))
		for i, f := range all {
			rows[i] = []any{f.ID, f.Severity, f.File, f.LineStart, f.Claim}
		}
		table(a.out, "carried", []string{"id", "severity", "file", "line", "claim"}, rows)
	}
	help(a.out,
		"Run `crc finding resolve <id> --fixed|--not-fixed|--partly --note \"<what the new commits show>\"` for each carried finding",
		fmt.Sprintf("Run `crc run start %d --kind review` and review only the diff from prior_head_sha to head_sha", round.ID))
	return nil
}

func findingResolve(a *app, args []string) error {
	fs := flags("finding resolve <id> --fixed|--not-fixed|--partly --note <text>")
	resolutions := map[string]*bool{
		"fixed":     fs.Bool("fixed", false, "the new commits fix it"),
		"not-fixed": fs.Bool("not-fixed", false, "nothing changed for it"),
		"partly":    fs.Bool("partly", false, "fixed in part"),
	}
	note := fs.String("note", "", "what the new commits show, with file:line (required)")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	fid, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	resolution := ""
	for name, set := range resolutions {
		if *set && resolution != "" {
			return fail{2, "pass exactly one of --fixed, --not-fixed, --partly", usageText(fs)}
		}
		if *set {
			resolution = name
		}
	}
	if resolution == "" || *note == "" {
		return fail{2, "one of --fixed, --not-fixed, --partly and --note are required", usageText(fs)}
	}
	f, err := a.st.Resolve(fid, resolution, *note)
	if err != nil {
		return err
	}
	obj(a.out, "finding", "id", f.ID, "round", f.RoundID, "severity", f.Severity, "resolution", f.Resolution)
	return nil
}

func printRun(a *app, r store.Run, note string) {
	obj(a.out, "run", "id", r.ID, "round", r.RoundID, "kind", r.Kind, "model", r.Model, "status", r.Status+note)
}

func runStart(a *app, args []string) error {
	fs := flags("run start <round> --kind review|adversarial [--model <name>]")
	kind := fs.String("kind", "", "review or adversarial (required)")
	model := fs.String("model", "", "model doing the run")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	roundID, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	if err := oneOf(fs, "kind", *kind, "review", "adversarial"); err != nil {
		return err
	}
	r, started, err := a.st.StartRun(roundID, *kind, *model)
	if err != nil {
		return err
	}
	note := ""
	if !started {
		note = " (already running, no-op)"
	}
	printRun(a, r, note)
	help(a.out,
		fmt.Sprintf("Run `crc finding add %d --severity <s> --claim \"<claim>\" --evidence \"<evidence>\" [--file <path> --line <n>]` per finding", r.ID),
		fmt.Sprintf("Run `crc run finish %d` when the run is done", r.ID))
	return nil
}

func runFinish(a *app, args []string) error {
	fs := flags("run finish <run>")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	runID, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	r, finished, err := a.st.FinishRun(runID)
	if err != nil {
		return err
	}
	note := ""
	if !finished {
		note = " (already finished, no-op)"
	}
	printRun(a, r, note)
	return nil
}

func printFinding(a *app, f store.Finding) {
	obj(a.out, "finding", "id", f.ID, "round", f.RoundID, "run", f.RunID, "severity", f.Severity,
		"file", f.File, "line_start", f.LineStart, "line_end", f.LineEnd, "snippet", f.Snippet,
		"claim", f.Claim, "evidence", f.Evidence, "suggestion", f.Suggestion,
		"ruling", f.Ruling, "ruling_reason", f.RulingReason, "decision", f.Decision,
		"carried_from", f.CarriedFrom, "resolution", f.Resolution, "resolution_note", f.ResolutionNote)
}

func findingAdd(a *app, args []string) error {
	fs := flags("finding add <run> --severity <s> --claim <text> --evidence <text> [flags]")
	var f store.Finding
	fs.StringVar(&f.Severity, "severity", "", "blocker, should-fix, nit or question (required)")
	fs.StringVar(&f.Claim, "claim", "", "one sentence: what is wrong (required)")
	fs.StringVar(&f.Evidence, "evidence", "", "why the claim is true (required)")
	fs.StringVar(&f.File, "file", "", "path in the diff; omit for a PR-level finding")
	fs.IntVar(&f.LineStart, "line", 0, "first line the finding anchors to")
	fs.IntVar(&f.LineEnd, "line-end", 0, "last line, defaults to --line")
	fs.StringVar(&f.Snippet, "snippet", "", "the offending code")
	fs.StringVar(&f.Suggestion, "suggestion", "", "the fix")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	if f.RunID, err = id(fs, pos[0]); err != nil {
		return err
	}
	if err := oneOf(fs, "severity", f.Severity, "blocker", "should-fix", "nit", "question"); err != nil {
		return err
	}
	if f.Claim == "" || f.Evidence == "" {
		return fail{2, "--claim and --evidence are required", usageText(fs)}
	}
	if f.LineEnd == 0 {
		f.LineEnd = f.LineStart
	}
	f, err = a.st.AddFinding(f)
	if err != nil {
		return err
	}
	obj(a.out, "finding", "id", f.ID, "round", f.RoundID, "severity", f.Severity, "ruling", f.Ruling)
	return nil
}

func printFindings(a *app, roundID int64) error {
	fs, err := a.st.Findings(roundID)
	if err != nil {
		return err
	}
	if len(fs) == 0 {
		fmt.Fprintf(a.out, "findings: 0 findings in round %d\n", roundID)
		return nil
	}
	rows := make([][]any, len(fs))
	for i, f := range fs {
		rows[i] = []any{f.ID, f.Severity, f.Ruling, f.Decision, f.File, f.LineStart, f.Claim}
	}
	table(a.out, "findings", []string{"id", "severity", "ruling", "decision", "file", "line", "claim"}, rows)
	help(a.out, "Run `crc finding view <id>` for evidence, snippet and ruling reason")
	return nil
}

func findingList(a *app, args []string) error {
	fs := flags("finding list <round>")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	roundID, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	if _, _, err := a.st.Round(roundID); err != nil {
		return err
	}
	return printFindings(a, roundID)
}

func findingView(a *app, args []string) error {
	fs := flags("finding view <id>")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	fid, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	f, err := a.st.Finding(fid)
	if err != nil {
		return err
	}
	printFinding(a, f)
	return nil
}

func roundView(a *app, args []string) error {
	fs := flags("round view <round>")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	roundID, err := id(fs, pos[0])
	if err != nil {
		return err
	}
	r, p, err := a.st.Round(roundID)
	if err != nil {
		return err
	}
	obj(a.out, "round", "id", r.ID, "n", r.N, "repo", p.Repo, "number", p.Number, "title", p.Title,
		"author", p.Author, "state", p.State, "head_sha", r.HeadSHA, "base_sha", r.BaseSHA, "url", p.URL)
	runs, err := a.st.Runs(roundID)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		fmt.Fprintf(a.out, "runs: 0 runs in round %d\n", roundID)
	} else {
		rows := make([][]any, len(runs))
		for i, run := range runs {
			rows[i] = []any{run.ID, run.Kind, run.Model, run.Status}
		}
		table(a.out, "runs", []string{"id", "kind", "model", "status"}, rows)
	}
	return printFindings(a, roundID)
}
