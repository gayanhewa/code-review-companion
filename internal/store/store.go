package store

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

var ErrNotFound = errors.New("not found")

type Store struct{ db *sql.DB }

type PR struct {
	ID                        int64
	Repo                      string
	Number                    int
	URL, Title, Author, State string
	Archived                  bool
}

type Round struct {
	ID, PRID                   int64
	N                          int
	HeadSHA, BaseSHA, Summary  string
	VerdictOverride, ReviewURL string
	// Dispatched: a review session was started for this round.
	Dispatched bool
}

// Counts reports how many findings are kept and how many still await a decision.
// A refuted finding left undecided counts as neither: it is dropped unless the user keeps it.
func Counts(fs []Finding) (kept, undecided int) {
	for _, f := range fs {
		switch f.Decision {
		case "keep":
			kept++
		case "undecided":
			if f.Ruling != "refuted" && f.Resolution != "fixed" {
				undecided++
			}
		}
	}
	return
}

// Verdict is the override when set. Otherwise a blocker or should-fix that is kept,
// or undecided and not refuted, means request changes.
func Verdict(fs []Finding, override string) string {
	if override != "" {
		return override
	}
	for _, f := range fs {
		stands := f.Resolution != "fixed" &&
			(f.Decision == "keep" || (f.Decision == "undecided" && f.Ruling != "refuted"))
		if stands && (f.Severity == "blocker" || f.Severity == "should-fix") {
			return "changes"
		}
	}
	return "approve"
}

type Run struct {
	ID, RoundID         int64
	Kind, Model, Status string
}

type Finding struct {
	ID, RoundID, RunID          int64
	File                        string
	LineStart, LineEnd          int
	Snippet, Severity           string
	Claim, Evidence, Suggestion string
	Ruling, RulingReason        string
	Decision                    string
	CarriedFrom                 int64
	Resolution, ResolutionNote  string
}

type QueueRow struct {
	PR       PR
	RoundID  int64
	N        int
	HeadSHA  string
	Findings int
}

func DefaultPath() string {
	if p := os.Getenv("CRC_DB"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "crc", "crc.db")
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// WAL and an immediate write lock: the CLI and the web server share this file from separate processes.
	db, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	migrations := []string{
		schema,
		`ALTER TABLE finding ADD COLUMN resolution_note TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE setting (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE repo (name TEXT PRIMARY KEY, dir TEXT NOT NULL, skill TEXT NOT NULL DEFAULT '')`,
		`ALTER TABLE pr ADD COLUMN archived_at TEXT`,
		`ALTER TABLE round ADD COLUMN dispatched_at TEXT`,
		// A saved dispatch command that is an earlier default was never customised. Dropping it lets
		// the current default apply, which the session check and cleanup defaults are paired with.
		`DELETE FROM setting WHERE key = 'dispatch_command' AND value IN (
			'rex window new "pr-$CRC_NUMBER" -c "$CRC_DIR" --focus=false -- claude "$CRC_PROMPT"',
			'rex window new "crc-$CRC_REPO-$CRC_NUMBER" -c "$CRC_DIR" --focus=false -- claude "$CRC_PROMPT"')`,
	}
	// schema.sql is always the latest shape, so a new database skips the steps after it.
	if version == 0 {
		migrations = migrations[:1]
	}
	for _, m := range migrations[min(version, len(migrations)):] {
		if _, err := db.Exec(m); err != nil {
			return nil, err
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 7`); err != nil {
		return nil, err
	}
	return &Store{db}, nil
}

// DispatchCommand is the setting holding the shell command that starts a review in a terminal.
const DispatchCommand = "dispatch_command"

var defaults = map[string]string{
	DispatchCommand: `rex window new "crc-$CRC_REPO-$CRC_NUMBER" -c "$CRC_DIR" --focus=false -- claude ${CRC_MODEL:+--model "$CRC_MODEL"} "$CRC_PROMPT"`,
	Models:          "fable\nopus\nsonnet\nhaiku",
	SessionCommand:  `rex window ls | grep -qF "crc-$CRC_REPO-$CRC_NUMBER"`,
	// A PR whose tab is already gone has nothing to clean up, so only close a tab that is listed.
	CleanupCommand: `! rex window ls | grep -qF "crc-$CRC_REPO-$CRC_NUMBER" || rex window close "crc-$CRC_REPO-$CRC_NUMBER"`,
}

// Models is the setting listing the models a review can be dispatched with, one per line.
// ReviewModel is the one used when a dispatch names none; empty leaves it to the agent.
const (
	Models      = "models"
	ReviewModel = "review_model"
)

// SessionCommand is the setting holding the shell command that exits 0 when a PR's terminal session is open.
const SessionCommand = "session_command"

func (s *Store) MarkDispatched(roundID int64) error {
	_, err := s.db.Exec(`UPDATE round SET dispatched_at = datetime('now') WHERE id = ?`, roundID)
	return err
}

// CleanupCommand is the setting holding the shell command that closes a PR's terminal session.
const CleanupCommand = "cleanup_command"

// ReviewSkill is the setting naming the review skill used when a repository maps none.
const ReviewSkill = "review_skill"

// Repo is a repository crc reviews: where it is checked out, and the review skill mapped to it.
type Repo struct{ Name, Dir, Skill string }

func (s *Store) Repos() ([]Repo, error) {
	rows, err := s.db.Query(`SELECT name, dir, skill FROM repo ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Repo
	for rows.Next() {
		var r Repo
		if err := rows.Scan(&r.Name, &r.Dir, &r.Skill); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SaveRepo(r Repo) error {
	_, err := s.db.Exec(`INSERT INTO repo (name, dir, skill) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET dir = excluded.dir, skill = excluded.skill`, r.Name, r.Dir, r.Skill)
	return err
}

func (s *Store) DeleteRepo(name string) error {
	_, err := s.db.Exec(`DELETE FROM repo WHERE name = ?`, name)
	return err
}

func (s *Store) Setting(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM setting WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return defaults[key], nil
	}
	return v, err
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO setting (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

func notFound(what string, id int64, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s %d: %w", what, id, ErrNotFound)
	}
	return err
}

// AddPR registers the PR and returns its round for head. A head the latest
// round hasn't seen opens the next round; opened reports whether it did.
func (s *Store) AddPR(p PR, head, base string) (pr PR, round Round, opened bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()

	if _, err = tx.Exec(`INSERT INTO pr (repo, number, url, title, author) VALUES (?,?,?,?,?)
		ON CONFLICT (repo, number) DO UPDATE SET title = excluded.title, archived_at = NULL`,
		p.Repo, p.Number, p.URL, p.Title, p.Author); err != nil {
		return
	}
	if err = tx.QueryRow(`SELECT id, repo, number, url, title, author, state FROM pr WHERE repo = ? AND number = ?`,
		p.Repo, p.Number).Scan(&pr.ID, &pr.Repo, &pr.Number, &pr.URL, &pr.Title, &pr.Author, &pr.State); err != nil {
		return
	}

	err = tx.QueryRow(`SELECT id, pr_id, n, head_sha, base_sha, summary FROM round WHERE pr_id = ? ORDER BY n DESC LIMIT 1`,
		pr.ID).Scan(&round.ID, &round.PRID, &round.N, &round.HeadSHA, &round.BaseSHA, &round.Summary)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err == nil && round.HeadSHA == head {
		return pr, round, false, tx.Commit()
	}

	priorID := round.ID
	round = Round{PRID: pr.ID, N: round.N + 1, HeadSHA: head, BaseSHA: base}
	res, err := tx.Exec(`INSERT INTO round (pr_id, n, head_sha, base_sha) VALUES (?,?,?,?)`, pr.ID, round.N, head, base)
	if err != nil {
		return
	}
	round.ID, _ = res.LastInsertId()
	// What the user asked for last round and the author has not fixed comes along to be checked again.
	if _, err = tx.Exec(`INSERT INTO finding (round_id, run_id, file, line_start, line_end, snippet, severity, claim, evidence, suggestion, carried_from)
		SELECT ?, run_id, file, line_start, line_end, snippet, severity, claim, evidence, suggestion, id FROM finding
		WHERE round_id = ? AND decision = 'keep' AND resolution != 'fixed'`, round.ID, priorID); err != nil {
		return
	}
	if _, err = tx.Exec(`UPDATE pr SET state = 'reviewing' WHERE id = ?`, pr.ID); err != nil {
		return
	}
	pr.State = "reviewing"
	return pr, round, true, tx.Commit()
}

func (s *Store) Round(id int64) (Round, PR, error) {
	var r Round
	var p PR
	err := s.db.QueryRow(`SELECT r.id, r.pr_id, r.n, r.head_sha, r.base_sha, r.summary, r.verdict_override, r.review_url, r.dispatched_at IS NOT NULL,
		p.id, p.repo, p.number, p.url, p.title, p.author, p.state, p.archived_at IS NOT NULL
		FROM round r JOIN pr p ON p.id = r.pr_id WHERE r.id = ?`, id).Scan(
		&r.ID, &r.PRID, &r.N, &r.HeadSHA, &r.BaseSHA, &r.Summary, &r.VerdictOverride, &r.ReviewURL, &r.Dispatched,
		&p.ID, &p.Repo, &p.Number, &p.URL, &p.Title, &p.Author, &p.State, &p.Archived)
	return r, p, notFound("round", id, err)
}

// Queue lists the PRs still in play. Archived lists the ones the user is done with.
func (s *Store) Queue() ([]QueueRow, error)    { return s.queue(false) }
func (s *Store) Archived() ([]QueueRow, error) { return s.queue(true) }

func (s *Store) PR(id int64) (PR, error) {
	var p PR
	err := s.db.QueryRow(`SELECT id, repo, number, url, title, author, state, archived_at IS NOT NULL FROM pr WHERE id = ?`, id).
		Scan(&p.ID, &p.Repo, &p.Number, &p.URL, &p.Title, &p.Author, &p.State, &p.Archived)
	return p, notFound("pr", id, err)
}

func (s *Store) SetArchived(prID int64, archived bool) error {
	_, err := s.db.Exec(`UPDATE pr SET archived_at = CASE WHEN ? THEN datetime('now') END WHERE id = ?`, archived, prID)
	return err
}

func (s *Store) queue(archived bool) ([]QueueRow, error) {
	// What needs the user comes first.
	rows, err := s.db.Query(`SELECT p.id, p.repo, p.number, p.url, p.title, p.author, p.state, r.id, r.n, r.head_sha,
		(SELECT count(*) FROM finding f WHERE f.round_id = r.id)
		FROM pr p JOIN round r ON r.pr_id = p.id AND r.n = (SELECT max(n) FROM round WHERE pr_id = p.id)
		WHERE (p.archived_at IS NOT NULL) = ?
		ORDER BY CASE p.state WHEN 're-review-needed' THEN 0 WHEN 'deciding' THEN 1 WHEN 'reviewing' THEN 2
			WHEN 'staged' THEN 3 WHEN 'waiting-on-author' THEN 4 ELSE 5 END, p.id DESC`, archived)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QueueRow
	for rows.Next() {
		var q QueueRow
		if err := rows.Scan(&q.PR.ID, &q.PR.Repo, &q.PR.Number, &q.PR.URL, &q.PR.Title, &q.PR.Author, &q.PR.State,
			&q.RoundID, &q.N, &q.HeadSHA, &q.Findings); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Store) run(id int64) (Run, error) {
	var r Run
	err := s.db.QueryRow(`SELECT id, round_id, kind, model, status FROM run WHERE id = ?`, id).
		Scan(&r.ID, &r.RoundID, &r.Kind, &r.Model, &r.Status)
	return r, notFound("run", id, err)
}

// StartRun returns the round's running run of this kind, starting one if there is none.
func (s *Store) StartRun(roundID int64, kind, model string) (Run, bool, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM run WHERE round_id = ? AND kind = ? AND status = 'running'`, roundID, kind).Scan(&id)
	if err == nil {
		r, err := s.run(id)
		return r, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, err
	}
	res, err := s.db.Exec(`INSERT INTO run (round_id, kind, model) SELECT id, ?, ? FROM round WHERE id = ?`, kind, model, roundID)
	if err != nil {
		return Run{}, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Run{}, false, notFound("round", roundID, sql.ErrNoRows)
	}
	id, _ = res.LastInsertId()
	r, err := s.run(id)
	return r, true, err
}

func (s *Store) FinishRun(id int64) (Run, bool, error) {
	res, err := s.db.Exec(`UPDATE run SET status = 'finished', finished_at = datetime('now') WHERE id = ? AND status = 'running'`, id)
	if err != nil {
		return Run{}, false, err
	}
	r, err := s.run(id)
	if err != nil {
		return Run{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 1 && r.Kind == "adversarial" {
		_, err = s.db.Exec(`UPDATE pr SET state = 'deciding'
			WHERE state = 'reviewing' AND id = (SELECT pr_id FROM round WHERE id = ?)`, r.RoundID)
	}
	return r, n == 1, err
}

func (s *Store) Runs(roundID int64) ([]Run, error) {
	rows, err := s.db.Query(`SELECT id, round_id, kind, model, status FROM run WHERE round_id = ? ORDER BY id`, roundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.RoundID, &r.Kind, &r.Model, &r.Status); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const findingCols = `id, round_id, run_id, file, line_start, line_end, snippet, severity,
	claim, evidence, suggestion, ruling, ruling_reason, decision, coalesce(carried_from, 0), resolution, resolution_note`

func scanFinding(row interface{ Scan(...any) error }) (Finding, error) {
	var f Finding
	err := row.Scan(&f.ID, &f.RoundID, &f.RunID, &f.File, &f.LineStart, &f.LineEnd, &f.Snippet, &f.Severity,
		&f.Claim, &f.Evidence, &f.Suggestion, &f.Ruling, &f.RulingReason, &f.Decision, &f.CarriedFrom, &f.Resolution, &f.ResolutionNote)
	return f, err
}

func (s *Store) AddFinding(f Finding) (Finding, error) {
	res, err := s.db.Exec(`INSERT INTO finding (round_id, run_id, file, line_start, line_end, snippet, severity, claim, evidence, suggestion)
		SELECT round_id, id, ?, ?, ?, ?, ?, ?, ?, ? FROM run WHERE id = ?`,
		f.File, f.LineStart, f.LineEnd, f.Snippet, f.Severity, f.Claim, f.Evidence, f.Suggestion, f.RunID)
	if err != nil {
		return Finding{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Finding{}, notFound("run", f.RunID, sql.ErrNoRows)
	}
	id, _ := res.LastInsertId()
	return s.Finding(id)
}

func (s *Store) Finding(id int64) (Finding, error) {
	f, err := scanFinding(s.db.QueryRow(`SELECT `+findingCols+` FROM finding WHERE id = ?`, id))
	return f, notFound("finding", id, err)
}

func (s *Store) JudgeFinding(id int64, ruling, reason, by string) (Finding, error) {
	if _, err := s.db.Exec(`UPDATE finding SET ruling = ?, ruling_reason = ?, ruling_by = ? WHERE id = ?`, ruling, reason, by, id); err != nil {
		return Finding{}, err
	}
	return s.Finding(id)
}

func (s *Store) Decide(id int64, decision string) (Finding, error) {
	if _, err := s.db.Exec(`UPDATE finding SET decision = ? WHERE id = ?`, decision, id); err != nil {
		return Finding{}, err
	}
	return s.Finding(id)
}

// Resolve records whether the author fixed a finding carried from the prior round.
func (s *Store) Resolve(id int64, resolution, note string) (Finding, error) {
	res, err := s.db.Exec(`UPDATE finding SET resolution = ?, resolution_note = ? WHERE id = ? AND carried_from IS NOT NULL`, resolution, note, id)
	if err != nil {
		return Finding{}, err
	}
	f, err := s.Finding(id)
	if err != nil {
		return Finding{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Finding{}, fmt.Errorf("finding %d was not carried from a prior round", id)
	}
	return f, nil
}

func (s *Store) Rounds(prID int64) ([]Round, error) {
	rows, err := s.db.Query(`SELECT id, pr_id, n, head_sha, base_sha FROM round WHERE pr_id = ? ORDER BY n`, prID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Round
	for rows.Next() {
		var r Round
		if err := rows.Scan(&r.ID, &r.PRID, &r.N, &r.HeadSHA, &r.BaseSHA); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SetPRState(prID int64, state string) error {
	_, err := s.db.Exec(`UPDATE pr SET state = ? WHERE id = ?`, state, prID)
	return err
}

func (s *Store) setRound(roundID int64, column, value string) error {
	res, err := s.db.Exec(`UPDATE round SET `+column+` = ? WHERE id = ?`, value, roundID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return notFound("round", roundID, sql.ErrNoRows)
	}
	return nil
}

func (s *Store) SetSummary(roundID int64, summary string) error {
	return s.setRound(roundID, "summary", summary)
}

func (s *Store) OverrideVerdict(roundID int64, verdict string) error {
	return s.setRound(roundID, "verdict_override", verdict)
}

// MarkStaged records the pending GitHub review and moves the PR to staged.
func (s *Store) MarkStaged(roundID int64, reviewURL string) error {
	if err := s.setRound(roundID, "review_url", reviewURL); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE pr SET state = 'staged' WHERE id = (SELECT pr_id FROM round WHERE id = ?)`, roundID)
	return err
}

func (s *Store) Findings(roundID int64) ([]Finding, error) {
	rows, err := s.db.Query(`SELECT `+findingCols+` FROM finding WHERE round_id = ? ORDER BY id`, roundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
