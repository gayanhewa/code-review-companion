package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crc/internal/gh"
	"crc/internal/store"
)

func setup(t *testing.T) func(args ...string) (string, int) {
	t.Setenv("CRC_DB", filepath.Join(t.TempDir(), "crc.db"))
	head := "aaa111"
	fetch = func(url string) (gh.PR, error) {
		return gh.PR{Repo: "acme/app", Number: 7, URL: url, Title: "Add rate limit", Author: "sam", HeadSHA: head, BaseSHA: "base00"}, nil
	}
	t.Cleanup(func() { fetch = gh.Fetch })
	return func(args ...string) (string, int) {
		if len(args) > 0 && args[0] == "push" {
			head = args[1]
			return "", 0
		}
		var out bytes.Buffer
		code := Main(args, &out)
		return out.String(), code
	}
}

func want(t *testing.T, out string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q:\n%s", s, out)
		}
	}
}

const url = "https://github.com/acme/app/pull/7"

func TestA_review_driven_through_the_cli_reads_back_with_its_runs_and_findings(t *testing.T) {
	crc := setup(t)

	out, _ := crc("add", url)
	want(t, out, "status: opened", "crc run start 1 --kind review")
	crc("run", "start", "1", "--kind", "review", "--model", "fable")
	out, code := crc("finding", "add", "1", "--severity", "blocker", "--file", "limit.go", "--line", "42",
		"--claim", "Limiter is shared across tenants, so one tenant can starve the rest", "--evidence", "limit.go:42 keys by route only")
	if code != 0 {
		t.Fatalf("finding add failed:\n%s", out)
	}
	crc("run", "finish", "1")

	out, _ = crc("round", "view", "1")
	want(t, out,
		"title: Add rate limit",
		"runs[1]{id,kind,model,status}:\n  1,review,fable,finished",
		`1,blocker,pending,undecided,limit.go,42,"Limiter is shared across tenants, so one tenant can starve the rest"`)
	out, _ = crc("finding", "view", "1")
	want(t, out, `evidence: "limit.go:42 keys by route only"`, "line_end: 42")
	out, _ = crc()
	want(t, out, "prs[1]{id,repo,number,title,state,round,findings}:\n  1,acme/app,7,Add rate limit,reviewing,1,1")
}

func TestAdding_a_known_pr_with_the_same_head_returns_the_existing_round(t *testing.T) {
	crc := setup(t)
	crc("add", url)

	out, code := crc("add", url)

	want(t, out, "id: 1", "n: 1", "no-op")
	if code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
}

func TestAdding_a_known_pr_after_the_author_pushes_opens_the_next_round(t *testing.T) {
	crc := setup(t)
	crc("add", url)
	crc("push", "bbb222")

	out, _ := crc("add", url)

	want(t, out, "id: 2", "n: 2", "head_sha: bbb222", "status: opened")
}

func TestFinishing_the_adversarial_run_moves_the_pr_to_deciding(t *testing.T) {
	crc := setup(t)
	crc("add", url)
	crc("run", "start", "1", "--kind", "adversarial")

	crc("run", "finish", "1")

	out, _ := crc("round", "view", "1")
	want(t, out, "state: deciding")
}

func reviewWithOneFinding(t *testing.T) func(args ...string) (string, int) {
	crc := setup(t)
	crc("add", url)
	crc("run", "start", "1", "--kind", "review")
	crc("finding", "add", "1", "--severity", "blocker", "--claim", "Limiter is shared across tenants", "--evidence", "keys by route only")
	return crc
}

func TestA_refuted_finding_keeps_the_judges_reason(t *testing.T) {
	crc := reviewWithOneFinding(t)

	crc("finding", "judge", "1", "--refuted", "--reason", "The key includes tenant id at limit.go:40", "--by", "opus")

	out, _ := crc("finding", "view", "1")
	want(t, out, "ruling: refuted", `ruling_reason: "The key includes tenant id at limit.go:40"`)
}

func TestA_ruling_without_a_reason_is_rejected(t *testing.T) {
	crc := reviewWithOneFinding(t)

	out, code := crc("finding", "judge", "1", "--confirmed")

	want(t, out, "--reason are required")
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestTwo_rulings_on_one_call_are_rejected(t *testing.T) {
	crc := reviewWithOneFinding(t)

	out, code := crc("finding", "judge", "1", "--confirmed", "--refuted", "--reason", "r")

	want(t, out, "pass exactly one of")
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestA_round_summary_is_stored_from_a_file(t *testing.T) {
	crc := reviewWithOneFinding(t)
	path := filepath.Join(t.TempDir(), "summary.txt")
	os.WriteFile(path, []byte("Adds a per-route rate limit.\nAC1: met\n"), 0o644)

	out, code := crc("round", "summary", "1", "--file", path)

	want(t, out, "round: 1 summary saved")
	if code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
}

func TestAn_export_holds_only_the_kept_findings_and_counts_the_undecided(t *testing.T) {
	crc := reviewWithOneFinding(t)
	crc("finding", "add", "1", "--severity", "nit", "--claim", "Typo in the log line", "--evidence", "limit.go:9")
	st, err := store.Open(store.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	st.Decide(1, "keep")
	st.Close()

	out, _ := crc("round", "export", "1")

	want(t, out, "verdict: changes", "kept: 1", "undecided: 1", "findings[1]{", "Limiter is shared across tenants", "1 findings are undecided")
	if strings.Contains(out, "Typo in the log line") {
		t.Errorf("export holds an undecided finding:\n%s", out)
	}
}

func TestStaging_the_review_moves_the_pr_to_staged(t *testing.T) {
	crc := reviewWithOneFinding(t)

	crc("round", "staged", "1", "--review-url", "https://github.com/acme/app/pull/7#pullrequestreview-1")

	out, _ := crc("round", "view", "1")
	want(t, out, "state: staged")
}

func keptFindingThenAuthorPushes(t *testing.T) func(args ...string) (string, int) {
	crc := reviewWithOneFinding(t)
	crc("finding", "add", "1", "--severity", "nit", "--claim", "Typo in the log line", "--evidence", "limit.go:9")
	st, err := store.Open(store.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	st.Decide(1, "keep")
	st.Decide(2, "drop")
	st.Close()
	crc("push", "bbb222")
	return crc
}

func TestThe_next_round_carries_only_what_was_kept(t *testing.T) {
	crc := keptFindingThenAuthorPushes(t)

	out, _ := crc("add", url)

	want(t, out, "n: 2", "prior_head_sha: aaa111", "carried[1]{id,severity,file,line,claim}:", "Limiter is shared across tenants", "crc finding resolve")
	if strings.Contains(out, "Typo in the log line") {
		t.Errorf("a dropped finding was carried:\n%s", out)
	}
}

func TestA_carried_finding_the_author_fixed_no_longer_blocks_approval(t *testing.T) {
	crc := keptFindingThenAuthorPushes(t)
	crc("add", url)

	crc("finding", "resolve", "3", "--fixed", "--note", "limit.go:42 now keys by tenant and route")

	out, _ := crc("round", "export", "2")
	want(t, out, "verdict: approve", "undecided: 0")
	out, _ = crc("finding", "view", "3")
	want(t, out, "carried_from: 1", "resolution: fixed")
}

func TestA_finding_raised_this_round_cannot_be_resolved_as_carried(t *testing.T) {
	crc := reviewWithOneFinding(t)

	out, code := crc("finding", "resolve", "1", "--fixed", "--note", "n")

	want(t, out, "error: finding 1 was not carried from a prior round")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

func onGitHub(t *testing.T, s gh.State) {
	fetchState = func(string) (gh.State, error) { return s, nil }
	t.Cleanup(func() { fetchState = gh.FetchState })
}

func TestAn_author_push_flips_the_pr_to_re_review_needed(t *testing.T) {
	crc := reviewWithOneFinding(t)
	onGitHub(t, gh.State{HeadSHA: "bbb222"})

	out, _ := crc("sync")

	want(t, out, "moved[1]{id,repo,number,from,to}:\n  1,acme/app,7,reviewing,re-review-needed")
}

func TestA_pr_merged_after_the_review_was_sent_is_done(t *testing.T) {
	crc := reviewWithOneFinding(t)
	crc("round", "staged", "1", "--review-url", "https://github.com/acme/app/pull/7#pullrequestreview-1")
	onGitHub(t, gh.State{HeadSHA: "aaa111", Closed: true})

	crc("sync")

	out, _ := crc("round", "view", "1")
	want(t, out, "state: done")
}

func TestA_pr_merged_while_its_review_is_in_progress_stays_on_the_queue(t *testing.T) {
	crc := reviewWithOneFinding(t)
	onGitHub(t, gh.State{HeadSHA: "bbb222", Closed: true})

	crc("sync")

	out, _ := crc("round", "view", "1")
	want(t, out, "state: reviewing")
}

func TestSubmitting_the_staged_review_moves_the_pr_to_waiting_on_author(t *testing.T) {
	crc := reviewWithOneFinding(t)
	crc("round", "staged", "1", "--review-url", "https://github.com/acme/app/pull/7#pullrequestreview-1")
	onGitHub(t, gh.State{HeadSHA: "aaa111", Reviewed: true})

	crc("sync")

	out, _ := crc("round", "view", "1")
	want(t, out, "state: waiting-on-author")
}

func TestA_review_submitted_before_crc_staged_anything_leaves_the_pr_where_it_is(t *testing.T) {
	crc := reviewWithOneFinding(t)
	onGitHub(t, gh.State{HeadSHA: "aaa111", Reviewed: true})

	out, _ := crc("sync")

	want(t, out, "moved: 0 PRs changed state")
}

func TestThe_review_guide_comes_out_of_the_binary(t *testing.T) {
	crc := setup(t)

	out, code := crc("guide", "review")

	want(t, out, "crc add <pr-url>", "crc guide judge", "crc round export")
	if code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
}

func TestStarting_a_run_that_is_already_running_returns_it(t *testing.T) {
	crc := setup(t)
	crc("add", url)
	crc("run", "start", "1", "--kind", "review")

	out, code := crc("run", "start", "1", "--kind", "review")

	want(t, out, "id: 1", "already running, no-op")
	if code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
}

func TestAn_unknown_flag_is_rejected_with_the_valid_flags_listed(t *testing.T) {
	crc := setup(t)

	out, code := crc("run", "start", "1", "--kid", "review")

	want(t, out, "error: flag provided but not defined: -kid", "--kind  review or adversarial")
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestA_finding_with_an_unknown_severity_is_rejected(t *testing.T) {
	crc := setup(t)

	out, code := crc("finding", "add", "1", "--severity", "major", "--claim", "c", "--evidence", "e")

	want(t, out, "error: --severity must be one of blocker, should-fix, nit, question")
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestA_finding_for_a_run_that_does_not_exist_is_an_error_with_a_way_out(t *testing.T) {
	crc := setup(t)

	out, code := crc("finding", "add", "9", "--severity", "nit", "--claim", "c", "--evidence", "e")

	want(t, out, "error: run 9: not found", "Run `crc` to list PRs")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

func TestA_round_the_page_opened_still_hands_the_session_what_to_recheck(t *testing.T) {
	crc := keptFindingThenAuthorPushes(t)
	crc("add", url)

	out, _ := crc("add", url)

	want(t, out, "n: 2", "prior_head_sha: aaa111", "Limiter is shared across tenants")
}
