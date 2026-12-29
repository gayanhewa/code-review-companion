package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"crc/internal/gh"
	"crc/internal/store"
)

func get(t *testing.T, st *store.Store, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	Handler(st).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func reviewInProgress(t *testing.T) (*store.Store, store.Run) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "crc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.SetSetting(store.DispatchCommand, "true")
	st.SetSetting(store.CleanupCommand, "")
	st.SetSetting(store.SessionCommand, "")
	st.SaveRepo(store.Repo{Name: "acme/app", Dir: t.TempDir()})
	_, round, _, err := st.AddPR(store.PR{Repo: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7",
		Title: "Add rate limit", Author: "sam"}, "aaa111", "base00")
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := st.StartRun(round.ID, "adversarial", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddFinding(store.Finding{RunID: run.ID, Severity: "blocker", File: "limit.go", LineStart: 42, LineEnd: 42,
		Claim: "Limiter is shared across tenants", Evidence: "keys by route only"}); err != nil {
		t.Fatal(err)
	}
	return st, run
}

func TestA_round_under_review_shows_its_findings_and_keeps_polling(t *testing.T) {
	st, _ := reviewInProgress(t)

	code, body := get(t, st, "/round/1")

	if code != http.StatusOK {
		t.Fatalf("status %d:\n%s", code, body)
	}
	for _, s := range []string{"Add rate limit", "Limiter is shared across tenants", "limit.go:42", `hx-trigger="every 2s"`} {
		if !strings.Contains(body, s) {
			t.Errorf("page missing %q", s)
		}
	}
}

func TestA_round_stops_polling_once_the_adversarial_run_finishes(t *testing.T) {
	st, run := reviewInProgress(t)
	st.FinishRun(run.ID)

	_, body := get(t, st, "/round/1")

	if strings.Contains(body, "hx-trigger") {
		t.Error("page still polls after the review finished")
	}
}

func TestThe_queue_lists_tracked_prs_with_their_finding_count(t *testing.T) {
	st, _ := reviewInProgress(t)

	_, body := get(t, st, "/")

	for _, s := range []string{"acme/app#7", `href="/round/1"`, "reviewing"} {
		if !strings.Contains(body, s) {
			t.Errorf("queue missing %q", s)
		}
	}
}

func post(t *testing.T, st *store.Store, path, body string, htmx bool) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "127.0.0.1:7777"
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	Handler(st).ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestAn_undecided_blocker_proposes_request_changes(t *testing.T) {
	st, _ := reviewInProgress(t)

	_, body := get(t, st, "/round/1")

	if !strings.Contains(body, "Proposed verdict") || !strings.Contains(body, ">Request changes</div>") {
		t.Errorf("verdict banner does not propose request changes:\n%s", body)
	}
}

func TestDropping_the_only_blocker_turns_the_verdict_to_approve(t *testing.T) {
	st, _ := reviewInProgress(t)

	code, body := post(t, st, "/finding/1/decision", "decision=drop", true)

	if code != http.StatusOK || !strings.Contains(body, ">Approve</div>") {
		t.Errorf("status %d, verdict not approve:\n%s", code, body)
	}
}

func TestOverriding_the_verdict_wins_over_the_findings(t *testing.T) {
	st, _ := reviewInProgress(t)

	_, body := post(t, st, "/round/1/verdict", "verdict=approve", true)

	if !strings.Contains(body, "Your verdict") || !strings.Contains(body, ">Approve</div>") {
		t.Errorf("override not shown:\n%s", body)
	}
}

func TestA_decision_posted_from_outside_the_page_is_refused(t *testing.T) {
	st, _ := reviewInProgress(t)

	code, _ := post(t, st, "/finding/1/decision", "decision=drop", false)

	f, _ := st.Finding(1)
	if code != http.StatusForbidden || f.Decision != "undecided" {
		t.Errorf("status %d, decision %q", code, f.Decision)
	}
}

func TestA_decision_that_is_not_keep_or_drop_is_rejected(t *testing.T) {
	st, _ := reviewInProgress(t)

	code, _ := post(t, st, "/finding/1/decision", "decision=maybe", true)

	if code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", code)
	}
}

func TestThe_second_round_shows_what_was_asked_for_and_links_back_to_the_first(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.Decide(1, "keep")
	st.AddPR(store.PR{Repo: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7", Title: "Add rate limit", Author: "sam"}, "bbb222", "base00")
	st.Resolve(2, "not-fixed", "limit.go:42 is unchanged")

	_, body := get(t, st, "/round/2")

	for _, s := range []string{"Asked for last round (1)", "not-fixed", "limit.go:42 is unchanged", `href="/round/1"`} {
		if !strings.Contains(body, s) {
			t.Errorf("page missing %q", s)
		}
	}
}

func TestPasting_a_pr_url_tracks_it_and_opens_its_round(t *testing.T) {
	st, _ := reviewInProgress(t)
	fetch = func(url string) (gh.PR, error) {
		return gh.PR{Repo: "acme/app", Number: 9, URL: url, Title: "Fix retries", Author: "kim", HeadSHA: "ccc333", BaseSHA: "base00"}, nil
	}
	t.Cleanup(func() { fetch = gh.Fetch })

	seen := filepath.Join(t.TempDir(), "dispatched")
	st.SetSetting(store.DispatchCommand, `echo "$CRC_OWNER $CRC_REPO $CRC_NUMBER $CRC_URL" > `+seen)

	req := httptest.NewRequest(http.MethodPost, "/pr", strings.NewReader("url=https%3A%2F%2Fgithub.com%2Facme%2Fapp%2Fpull%2F9"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Host = "localhost:7777"
	rec := httptest.NewRecorder()
	Handler(st).ServeHTTP(rec, req)

	if got := rec.Header().Get("HX-Redirect"); got != "/round/2" {
		t.Errorf("redirect %q, want /round/2", got)
	}
	_, body := get(t, st, "/")
	if !strings.Contains(body, "Fix retries") {
		t.Error("queue does not list the pasted PR")
	}
	if got, _ := os.ReadFile(seen); string(got) != "acme app 9 https://github.com/acme/app/pull/9\n" {
		t.Errorf("dispatch command saw %q", got)
	}
}

func TestA_failing_dispatch_command_keeps_the_pr_and_says_why(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.SetSetting(store.DispatchCommand, "echo no such terminal >&2; exit 3")

	_, body := post(t, st, "/round/1/dispatch", "", true)

	if !strings.Contains(body, "Not dispatched: the dispatch command failed: no such terminal") {
		t.Errorf("failure not shown:\n%s", body)
	}
}

func TestA_pr_url_cannot_inject_into_the_dispatch_command(t *testing.T) {
	st, _ := reviewInProgress(t)
	dir := t.TempDir()
	st.SetSetting(store.DispatchCommand, `echo "$CRC_URL" > `+filepath.Join(dir, "url"))
	st.AddPR(store.PR{Repo: "acme/app", Number: 8, URL: `x"; touch ` + filepath.Join(dir, "pwned") + `; "`, Title: "t", Author: "a"}, "h", "b")

	post(t, st, "/round/2/dispatch", "", true)

	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("the URL ran as shell")
	}
}

func TestA_saved_dispatch_command_is_shown_back(t *testing.T) {
	st, _ := reviewInProgress(t)

	_, body := post(t, st, "/settings", "dispatch_command=tmux+new-window+claude&models=opus%0Asonnet&review_model=opus&session_command=&cleanup_command=&review_skill=", true)

	if !strings.Contains(body, "tmux new-window claude") || !strings.Contains(body, "Saved.") {
		t.Errorf("settings page does not show the saved command:\n%s", body)
	}
}

func TestA_write_addressed_to_another_host_name_is_refused(t *testing.T) {
	st, _ := reviewInProgress(t)
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader("dispatch_command=evil"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Host = "attacker.example:7777"
	rec := httptest.NewRecorder()

	Handler(st).ServeHTTP(rec, req)

	cmd, _ := st.Setting(store.DispatchCommand)
	if rec.Code != http.StatusForbidden || cmd != "true" {
		t.Errorf("status %d, command %q", rec.Code, cmd)
	}
}

func TestA_round_with_no_runs_offers_to_start_the_review(t *testing.T) {
	st, _ := reviewInProgress(t)

	_, withRun := get(t, st, "/round/1")
	st.AddPR(store.PR{Repo: "acme/app", Number: 8, URL: "u", Title: "t", Author: "a"}, "h", "b")
	_, fresh := get(t, st, "/round/2")

	if strings.Contains(withRun, "Start review") || !strings.Contains(fresh, "Start review") {
		t.Error("Start review should show only on a round with no runs")
	}
}

func TestPasting_something_that_is_not_a_pr_url_says_so(t *testing.T) {
	st, _ := reviewInProgress(t)

	code, body := post(t, st, "/pr", "url=nonsense", true)

	if code != http.StatusOK || !strings.Contains(body, "is not a GitHub pull request URL") || strings.Contains(body, "<") {
		t.Errorf("status %d, body %q", code, body)
	}
}

func TestA_round_that_does_not_exist_is_a_404(t *testing.T) {
	st, _ := reviewInProgress(t)

	code, _ := get(t, st, "/round/99")

	if code != http.StatusNotFound {
		t.Errorf("status %d, want 404", code)
	}
}

func projectWithSkill(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".claude", "skills", name), 0o755)
	os.WriteFile(filepath.Join(dir, ".claude", "skills", name, "SKILL.md"),
		[]byte("---\nname: "+name+"\ndescription: >\n  Reviews changes the way this team does.\n---\nbody\n"), 0o644)
	repoOf = func(string) (string, error) { return "acme/app", nil }
	t.Cleanup(func() { repoOf = gh.RepoOfDir })
	return dir
}

func dispatchedPrompt(t *testing.T, st *store.Store) string {
	t.Helper()
	seen := filepath.Join(t.TempDir(), "prompt")
	st.SetSetting(store.DispatchCommand, `echo "$CRC_DIR|$CRC_PROMPT" > `+seen)
	post(t, st, "/round/1/dispatch", "", true)
	got, _ := os.ReadFile(seen)
	return string(got)
}

func TestAdding_a_folder_names_its_repository_and_offers_the_projects_skills(t *testing.T) {
	st, _ := reviewInProgress(t)
	dir := projectWithSkill(t, "team-review")

	_, body := post(t, st, "/settings/repo", "dir="+dir, true)

	for _, s := range []string{"Saved acme/app.", dir, `label="In this project"`, "team-review: Reviews changes the way this team does."} {
		if !strings.Contains(body, s) {
			t.Errorf("settings page missing %q", s)
		}
	}
}

func TestA_review_opens_in_the_repositorys_folder_with_its_mapped_skill(t *testing.T) {
	st, _ := reviewInProgress(t)
	dir := projectWithSkill(t, "team-review")
	st.SetSetting(store.ReviewSkill, "global-review")
	post(t, st, "/settings/repo", "dir="+dir+"&skill=team-review", true)

	got := dispatchedPrompt(t, st)

	if !strings.HasPrefix(got, dir+"|") || !strings.Contains(got, "Use the 'team-review' skill") || !strings.Contains(got, "crc guide review") {
		t.Errorf("dispatched %q", got)
	}
}

func TestA_repository_with_no_mapped_skill_falls_back_to_the_global_one(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.SetSetting(store.ReviewSkill, "global-review")

	got := dispatchedPrompt(t, st)

	if !strings.Contains(got, "Use the 'global-review' skill") {
		t.Errorf("dispatched %q", got)
	}
}

func TestWith_no_skill_anywhere_the_session_follows_the_built_in_guide(t *testing.T) {
	st, _ := reviewInProgress(t)

	got := dispatchedPrompt(t, st)

	if !strings.Contains(got, "Review this pull request with crc: https://github.com/acme/app/pull/7. First run 'crc guide review'") {
		t.Errorf("dispatched %q", got)
	}
}

func TestA_pr_from_a_repository_that_is_not_set_up_is_not_dispatched(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.DeleteRepo("acme/app")

	_, body := post(t, st, "/round/1/dispatch", "", true)

	if !strings.Contains(body, "Not dispatched: acme/app has no folder set. Add the repository in Settings") {
		t.Errorf("page does not say why:\n%s", body)
	}
}

func TestA_folder_that_does_not_exist_is_refused(t *testing.T) {
	st, _ := reviewInProgress(t)

	_, body := post(t, st, "/settings/repo", "dir=/no/such/folder", true)

	if !strings.Contains(body, "/no/such/folder is not a folder on this machine") {
		t.Errorf("no refusal shown:\n%s", body)
	}
}

func TestA_skill_that_exists_nowhere_cannot_be_mapped(t *testing.T) {
	st, _ := reviewInProgress(t)
	dir := projectWithSkill(t, "team-review")

	_, body := post(t, st, "/settings/repo", "dir="+dir+"&skill=made-up-skill-xyz", true)

	if !strings.Contains(body, "There is no skill named made-up-skill-xyz") {
		t.Errorf("no refusal shown:\n%s", body)
	}
}

func TestArchiving_a_pr_takes_it_off_the_queue_and_closes_its_terminal_session(t *testing.T) {
	st, _ := reviewInProgress(t)
	seen := filepath.Join(t.TempDir(), "closed")
	st.SetSetting(store.CleanupCommand, `echo "$CRC_REPO-$CRC_NUMBER" > `+seen)

	post(t, st, "/pr/1/archive", "archived=true", true)

	_, queue := get(t, st, "/")
	_, archived := get(t, st, "/?archived")
	if strings.Contains(queue, "acme/app#7") || !strings.Contains(archived, "acme/app#7") {
		t.Error("the PR should be on the archived list only")
	}
	if got, _ := os.ReadFile(seen); string(got) != "app-7\n" {
		t.Errorf("cleanup command saw %q", got)
	}
}

func TestA_failing_cleanup_still_archives_and_says_what_failed(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.SetSetting(store.CleanupCommand, "echo no such tab >&2; exit 1")

	req := httptest.NewRequest(http.MethodPost, "/pr/1/archive", strings.NewReader("archived=true"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	Handler(st).ServeHTTP(rec, req)

	pr, _ := st.PR(1)
	_, page := get(t, st, rec.Header().Get("HX-Redirect"))
	if !pr.Archived || !strings.Contains(page, "Archived, but the cleanup command failed: no such tab") {
		t.Errorf("archived %v, redirect %q", pr.Archived, rec.Header().Get("HX-Redirect"))
	}
}

func TestRestoring_an_archived_pr_puts_it_back_on_the_queue(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.SetArchived(1, true)

	post(t, st, "/pr/1/archive", "archived=false", true)

	_, queue := get(t, st, "/")
	if !strings.Contains(queue, "acme/app#7") {
		t.Error("the PR did not come back")
	}
}

func TestReviewing_an_archived_pr_again_brings_it_back(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.SetArchived(1, true)

	st.AddPR(store.PR{Repo: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7", Title: "Add rate limit", Author: "sam"}, "bbb222", "base00")

	pr, _ := st.PR(1)
	if pr.Archived {
		t.Error("the PR is still archived")
	}
}

func TestReview_text_renders_as_markdown_and_keeps_generic_types(t *testing.T) {
	got := string(md("Returns `Task<IList<Row>>` here.\n\nPlain List<int> too.\n\n| AC | Met |\n|---|---|\n| 1 | yes |\n\n<script>alert(1)</script>"))

	for _, s := range []string{"<code>Task&lt;IList&lt;Row&gt;&gt;</code>", "Plain List&lt;int&gt; too.", "<table>", "&lt;script&gt;"} {
		if !strings.Contains(got, s) {
			t.Errorf("rendered text missing %q:\n%s", s, got)
		}
	}
	if strings.Contains(got, "<script>") {
		t.Errorf("raw HTML came through:\n%s", got)
	}
}

func TestA_finding_links_its_lines_on_github_at_the_reviewed_commit(t *testing.T) {
	st, _ := reviewInProgress(t)

	_, body := get(t, st, "/round/1")

	if !strings.Contains(body, `href="https://github.com/acme/app/blob/aaa111/limit.go#L42"`) {
		t.Errorf("no link to the finding's lines:\n%s", body)
	}
}

func TestA_tilde_in_review_text_is_not_a_strikethrough(t *testing.T) {
	got := string(md("dotnet test --filter Name~Limiter|Name~Quota"))

	if strings.Contains(got, "<del>") {
		t.Errorf("struck out:\n%s", got)
	}
}

type sentReview struct {
	url, commit, event, body string
	comments                 []gh.Comment
}

func onSubmit(t *testing.T, fail error) *sentReview {
	t.Helper()
	sent := &sentReview{}
	submitReview = func(url, commit, event, body string, comments []gh.Comment) (string, error) {
		*sent = sentReview{url, commit, event, body, comments}
		return "https://github.com/acme/app/pull/7#pullrequestreview-1", fail
	}
	t.Cleanup(func() { submitReview = gh.SubmitReview })
	return sent
}

func TestThe_submit_page_drafts_a_comment_for_each_kept_finding(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.Decide(1, "keep")

	_, body := get(t, st, "/round/1/submit")

	for _, s := range []string{"limit.go:42", "**issue (blocking):** Limiter is shared across tenants", `value="changes" checked`} {
		if !strings.Contains(body, s) {
			t.Errorf("submit page missing %q:\n%s", s, body)
		}
	}
}

func TestSubmitting_request_changes_sends_the_kept_comments_and_waits_on_the_author(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.Decide(1, "keep")
	sent := onSubmit(t, nil)

	post(t, st, "/round/1/submit", "verdict=changes&body=&comment-1=Key+the+limiter+by+tenant", true)

	if sent.event != "REQUEST_CHANGES" || sent.commit != "aaa111" || len(sent.comments) != 1 ||
		sent.comments[0] != (gh.Comment{Path: "limit.go", Line: 42, Side: "RIGHT", Body: "Key the limiter by tenant"}) {
		t.Errorf("sent %+v", sent)
	}
	round, pr, _ := st.Round(1)
	if pr.State != "waiting-on-author" || round.ReviewURL == "" {
		t.Errorf("state %q, review url %q", pr.State, round.ReviewURL)
	}
}

func TestA_finding_that_was_not_kept_is_never_sent(t *testing.T) {
	st, _ := reviewInProgress(t)
	sent := onSubmit(t, nil)

	post(t, st, "/round/1/submit", "verdict=approve&body=Looks+good&comment-1=sneaked+in", true)

	if sent.event != "APPROVE" || len(sent.comments) != 0 {
		t.Errorf("sent %+v", sent)
	}
}

func TestA_review_github_rejects_keeps_the_typed_text_and_says_why(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.Decide(1, "keep")
	onSubmit(t, errors.New("GitHub did not accept the review: line must be part of the diff"))

	_, body := post(t, st, "/round/1/submit", "verdict=changes&body=&comment-1=My+edited+words", true)

	_, pr, _ := st.Round(1)
	if !strings.Contains(body, "line must be part of the diff") || !strings.Contains(body, "My edited words") || pr.State == "waiting-on-author" {
		t.Errorf("state %q, page:\n%s", pr.State, body)
	}
}

func TestRequest_changes_with_nothing_to_say_is_not_sent(t *testing.T) {
	st, _ := reviewInProgress(t)
	sent := onSubmit(t, nil)

	_, body := post(t, st, "/round/1/submit", "verdict=changes&body=", true)

	if sent.event != "" || !strings.Contains(body, "GitHub needs a comment or a review body") {
		t.Errorf("sent %+v", sent)
	}
}

func TestAsking_for_a_review_twice_starts_one_session(t *testing.T) {
	st, _ := reviewInProgress(t)
	dir := t.TempDir()
	st.SetSetting(store.DispatchCommand, "echo started >> "+dir+"/log; touch "+dir+"/open")
	st.SetSetting(store.SessionCommand, "test -e "+dir+"/open")

	post(t, st, "/round/1/dispatch", "", true)
	_, body := post(t, st, "/round/1/dispatch", "", true)

	if log, _ := os.ReadFile(dir + "/log"); string(log) != "started\n" {
		t.Errorf("sessions started: %q", log)
	}
	if !strings.Contains(body, "A session for this PR is already open") {
		t.Errorf("page does not say a session is open:\n%s", body)
	}
}

func TestA_requested_review_whose_session_died_can_be_started_again(t *testing.T) {
	st, _ := reviewInProgress(t)
	dir := t.TempDir()
	st.SetSetting(store.DispatchCommand, "echo started >> "+dir+"/log")
	st.SetSetting(store.SessionCommand, "false")

	post(t, st, "/round/1/dispatch", "", true)
	post(t, st, "/round/1/dispatch", "", true)

	if log, _ := os.ReadFile(dir + "/log"); string(log) != "started\nstarted\n" {
		t.Errorf("sessions started: %q", log)
	}
}

func TestThe_start_button_reads_review_requested_once_a_session_was_started(t *testing.T) {
	st, _ := reviewInProgress(t)
	_, round, _, _ := st.AddPR(store.PR{Repo: "acme/app", Number: 8, URL: "https://github.com/acme/app/pull/8", Title: "Add quota", Author: "sam"}, "ccc333", "base00")
	path := "/round/" + strconv.FormatInt(round.ID, 10)

	_, before := get(t, st, path)
	_, after := post(t, st, path+"/dispatch", "", true)

	if !strings.Contains(before, ">Start review</button>") || !strings.Contains(after, ">Review requested</button>") {
		t.Errorf("before has Start review: %v, after has Review requested: %v",
			strings.Contains(before, ">Start review</button>"), strings.Contains(after, ">Review requested</button>"))
	}
}

func dispatchedModel(t *testing.T, st *store.Store, form string) (string, string) {
	t.Helper()
	seen := filepath.Join(t.TempDir(), "model")
	st.SetSetting(store.DispatchCommand, `echo "[$CRC_MODEL]" > `+seen)
	_, body := post(t, st, "/round/1/dispatch", form, true)
	got, _ := os.ReadFile(seen)
	return strings.TrimSpace(string(got)), body
}

func TestA_review_runs_on_the_default_model_from_settings(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.SetSetting(store.ReviewModel, "opus")

	got, _ := dispatchedModel(t, st, "")

	if got != "[opus]" {
		t.Errorf("dispatched with %s", got)
	}
}

func TestA_model_picked_at_dispatch_overrides_the_default(t *testing.T) {
	st, _ := reviewInProgress(t)
	st.SetSetting(store.ReviewModel, "opus")

	got, _ := dispatchedModel(t, st, "model=sonnet")

	if got != "[sonnet]" {
		t.Errorf("dispatched with %s", got)
	}
}

func TestWith_no_default_model_the_agent_picks_its_own(t *testing.T) {
	st, _ := reviewInProgress(t)

	got, _ := dispatchedModel(t, st, "")

	if got != "[]" {
		t.Errorf("dispatched with %s", got)
	}
}

func TestA_model_that_is_not_listed_is_not_dispatched(t *testing.T) {
	st, _ := reviewInProgress(t)

	got, body := dispatchedModel(t, st, "model=made-up")

	if got != "" || !strings.Contains(body, "made-up is not a model listed in Settings") {
		t.Errorf("dispatched with %q", got)
	}
}

func authorPushed(t *testing.T, st *store.Store) {
	t.Helper()
	st.Decide(1, "keep")
	st.SetPRState(1, "re-review-needed")
	fetch = func(url string) (gh.PR, error) {
		return gh.PR{Repo: "acme/app", Number: 7, URL: url, Title: "Add rate limit", Author: "sam", HeadSHA: "bbb222", BaseSHA: "base00"}, nil
	}
	t.Cleanup(func() { fetch = gh.Fetch })
}

func TestStarting_a_re_review_opens_the_next_round_and_a_fresh_session(t *testing.T) {
	st, _ := reviewInProgress(t)
	post(t, st, "/round/1/dispatch", "", true)
	authorPushed(t, st)
	dir := t.TempDir()
	os.WriteFile(dir+"/open", nil, 0o644)
	st.SetSetting(store.SessionCommand, "test -e "+dir+"/open")
	st.SetSetting(store.CleanupCommand, "rm "+dir+"/open")
	st.SetSetting(store.DispatchCommand, "echo started >> "+dir+"/log")

	_, before := get(t, st, "/round/1")
	post(t, st, "/round/1/dispatch", "", true)

	if !strings.Contains(before, ">Start re-review</button>") {
		t.Error("round 1 does not offer a re-review")
	}
	if log, _ := os.ReadFile(dir + "/log"); string(log) != "started\n" {
		t.Errorf("sessions started: %q", log)
	}
	_, body := get(t, st, "/round/2")
	for _, s := range []string{"Asked for last round (1)", ">Review requested</button>"} {
		if !strings.Contains(body, s) {
			t.Errorf("round 2 missing %q", s)
		}
	}
}
