package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"crc/internal/gh"
	"crc/internal/store"
)

//go:embed static templates
var files embed.FS

var (
	fetch  = gh.Fetch
	repoOf = gh.RepoOfDir
)

var pages = map[string]*template.Template{
	"queue":    page("queue.html"),
	"round":    page("round.html"),
	"settings": page("settings.html"),
	"submit":   page("submit.html"),
}

func page(name string) *template.Template {
	return template.Must(template.New("").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name))
}

type group struct {
	Ruling   string
	Findings []store.Finding
}

func Handler(st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(files))

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		archived := r.URL.Query().Has("archived")
		list := st.Queue
		if archived {
			list = st.Archived
		}
		q, err := list()
		if err != nil {
			fail(w, err)
			return
		}
		names, fallback, err := models(st)
		if err != nil {
			fail(w, err)
			return
		}
		render(w, "queue", map[string]any{"Rows": q, "Archived": archived, "Note": r.URL.Query().Get("note"),
			"Models": names, "ReviewModel": fallback})
	})

	// Archiving a PR also closes its terminal session. A cleanup that fails does not undo the archive.
	mux.HandleFunc("POST /pr/{id}/archive", func(w http.ResponseWriter, r *http.Request) {
		id, ok := mutation(w, r, "archived", "true", "false")
		if !ok {
			return
		}
		pr, err := st.PR(id)
		if err == nil {
			err = st.SetArchived(id, r.FormValue("archived") == "true")
		}
		if err != nil {
			fail(w, err)
			return
		}
		to := "/"
		if r.FormValue("archived") == "false" {
			to = "/?archived"
		} else if _, err := hook(st, store.CleanupCommand, pr); err != nil {
			to = "/?note=" + url.QueryEscape("Archived, but "+err.Error())
		}
		w.Header().Set("HX-Redirect", to)
	})

	mux.HandleFunc("POST /pr", func(w http.ResponseWriter, r *http.Request) {
		if !trusted(w, r) {
			return
		}
		p, err := fetch(strings.TrimSpace(r.FormValue("url")))
		var pr store.PR
		var round store.Round
		if err == nil {
			pr, round, _, err = st.AddPR(store.PR{Repo: p.Repo, Number: p.Number, URL: p.URL, Title: p.Title, Author: p.Author},
				p.HeadSHA, p.BaseSHA)
		}
		if err == nil {
			if _, err = dispatch(st, pr, round.ID, r.FormValue("model")); err != nil {
				err = fmt.Errorf("the PR is tracked, but %w", err)
			}
		}
		if err != nil {
			// 200 so htmx swaps the message into the form's error slot.
			template.HTMLEscape(w, []byte(err.Error()))
			return
		}
		w.Header().Set("HX-Redirect", "/round/"+strconv.FormatInt(round.ID, 10))
	})

	mux.HandleFunc("GET /round/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := pathID(w, r); ok {
			renderRound(w, st, id, "")
		}
	})

	mux.HandleFunc("POST /round/{id}/dispatch", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok || !trusted(w, r) {
			return
		}
		_, pr, err := st.Round(id)
		if err != nil {
			fail(w, err)
			return
		}
		if pr.State == "re-review-needed" {
			next, err := reReview(st, pr, r.FormValue("model"))
			if err != nil {
				renderRound(w, st, id, "Not dispatched: "+err.Error())
				return
			}
			w.Header().Set("HX-Redirect", "/round/"+strconv.FormatInt(next, 10))
			return
		}
		notice := "Review dispatched to a terminal session."
		if open, err := dispatch(st, pr, id, r.FormValue("model")); err != nil {
			notice = "Not dispatched: " + err.Error()
		} else if open {
			notice = "A session for this PR is already open. Nothing new was started."
		}
		renderRound(w, st, id, notice)
	})

	mux.HandleFunc("POST /finding/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
		id, ok := mutation(w, r, "decision", "keep", "drop", "undecided")
		if !ok {
			return
		}
		f, err := st.Decide(id, r.FormValue("decision"))
		if err != nil {
			fail(w, err)
			return
		}
		renderRound(w, st, f.RoundID, "")
	})

	mux.HandleFunc("POST /round/{id}/verdict", func(w http.ResponseWriter, r *http.Request) {
		id, ok := mutation(w, r, "verdict", "", "approve", "changes")
		if !ok {
			return
		}
		if err := st.OverrideVerdict(id, r.FormValue("verdict")); err != nil {
			fail(w, err)
			return
		}
		renderRound(w, st, id, "")
	})

	mux.HandleFunc("GET /round/{id}/submit", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := pathID(w, r); ok {
			renderSubmit(w, r, st, id, "")
		}
	})
	mux.HandleFunc("POST /round/{id}/submit", func(w http.ResponseWriter, r *http.Request) { submit(w, r, st) })

	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) { renderSettings(w, st, "", "") })

	mux.HandleFunc("POST /settings", func(w http.ResponseWriter, r *http.Request) {
		if !trusted(w, r) {
			return
		}
		name := r.FormValue("review_skill")
		if name != "" && !hasSkill(globalSkills(), name) {
			renderSettings(w, st, "", "There is no global skill named "+name+".")
			return
		}
		list := strings.Join(strings.Fields(r.FormValue("models")), "\n")
		model := r.FormValue("review_model")
		if model != "" && !slices.Contains(strings.Fields(list), model) {
			renderSettings(w, st, "", model+" is the default model but is not in the list of models.")
			return
		}
		err := st.SetSetting(store.DispatchCommand, strings.TrimSpace(r.FormValue("dispatch_command")))
		if err == nil {
			err = st.SetSetting(store.Models, list)
		}
		if err == nil {
			err = st.SetSetting(store.ReviewModel, model)
		}
		if err == nil {
			err = st.SetSetting(store.SessionCommand, strings.TrimSpace(r.FormValue("session_command")))
		}
		if err == nil {
			err = st.SetSetting(store.CleanupCommand, strings.TrimSpace(r.FormValue("cleanup_command")))
		}
		if err == nil {
			err = st.SetSetting(store.ReviewSkill, name)
		}
		if err != nil {
			fail(w, err)
			return
		}
		renderSettings(w, st, "Saved.", "")
	})

	mux.HandleFunc("POST /settings/repo", func(w http.ResponseWriter, r *http.Request) {
		if !trusted(w, r) {
			return
		}
		dir := strings.TrimSpace(r.FormValue("dir"))
		if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(dir, "~/") {
			dir = filepath.Join(home, dir[2:])
		}
		if info, err := os.Stat(dir); !filepath.IsAbs(dir) || err != nil || !info.IsDir() {
			renderSettings(w, st, "", dir+" is not a folder on this machine. Give its full path.")
			return
		}
		name, err := repoOf(dir)
		if err != nil {
			renderSettings(w, st, "", err.Error())
			return
		}
		mapped := r.FormValue("skill")
		if mapped != "" && !hasSkill(skillsIn(dir), mapped) && !hasSkill(globalSkills(), mapped) {
			renderSettings(w, st, "", "There is no skill named "+mapped+" in "+name+" or globally.")
			return
		}
		if err := st.SaveRepo(store.Repo{Name: name, Dir: dir, Skill: mapped}); err != nil {
			fail(w, err)
			return
		}
		renderSettings(w, st, "Saved "+name+".", "")
	})

	mux.HandleFunc("POST /settings/repo/delete", func(w http.ResponseWriter, r *http.Request) {
		if !trusted(w, r) {
			return
		}
		if err := st.DeleteRepo(r.FormValue("name")); err != nil {
			fail(w, err)
			return
		}
		renderSettings(w, st, "Removed "+r.FormValue("name")+".", "")
	})
	return mux
}

type repoView struct {
	store.Repo
	Skills []skill
}

func renderSettings(w http.ResponseWriter, st *store.Store, notice, problem string) {
	cmd, err := st.Setting(store.DispatchCommand)
	if err != nil {
		fail(w, err)
		return
	}
	session, err := st.Setting(store.SessionCommand)
	if err != nil {
		fail(w, err)
		return
	}
	cleanup, err := st.Setting(store.CleanupCommand)
	if err != nil {
		fail(w, err)
		return
	}
	fallback, err := st.Setting(store.ReviewSkill)
	if err != nil {
		fail(w, err)
		return
	}
	list, model, err := models(st)
	if err != nil {
		fail(w, err)
		return
	}
	repos, err := st.Repos()
	if err != nil {
		fail(w, err)
		return
	}
	views := make([]repoView, len(repos))
	for i, r := range repos {
		views[i] = repoView{r, skillsIn(r.Dir)}
	}
	render(w, "settings", map[string]any{
		"DispatchCommand": cmd, "CleanupCommand": cleanup, "SessionCommand": session, "ReviewSkill": fallback, "Models": list, "ReviewModel": model, "Global": globalSkills(), "Repos": views,
		"Notice": notice, "Problem": problem,
	})
}

// models returns the models a review can run on, and the default one ("" leaves it to the agent).
func models(st *store.Store) ([]string, string, error) {
	list, err := st.Setting(store.Models)
	if err != nil {
		return nil, "", err
	}
	fallback, err := st.Setting(store.ReviewModel)
	return strings.Fields(list), fallback, err
}

// reviewPrompt opens the dispatched session. The skill mapped to the repository wins,
// then the global fallback, then crc's built-in guide alone.
func reviewPrompt(st *store.Store, pr store.PR, repo store.Repo) (string, error) {
	name := repo.Skill
	if name == "" {
		var err error
		if name, err = st.Setting(store.ReviewSkill); err != nil {
			return "", err
		}
	}
	if name == "" {
		return "Review this pull request with crc: " + pr.URL + ". First run 'crc guide review' and follow it exactly.", nil
	}
	return "Review this pull request: " + pr.URL + ". Use the '" + name + "' skill for how to review in this repository. " +
		"Record the review in crc as you go: first run 'crc guide review' and follow its steps for registering, " +
		"recording findings, the adversarial pass and the hand over.", nil
}

// dispatch starts a review of pr in a terminal session, in the repository's folder.
// It reports true, and starts nothing, when the PR's session is already open.
func dispatch(st *store.Store, pr store.PR, roundID int64, model string) (bool, error) {
	open, err := launch(st, pr, model)
	if err == nil {
		err = st.MarkDispatched(roundID)
	}
	return open, err
}

// reReview opens the next round at the PR's new head and starts its review.
// The last round's session is closed first, or it would count as this round's.
func reReview(st *store.Store, pr store.PR, model string) (int64, error) {
	p, err := fetch(pr.URL)
	if err != nil {
		return 0, err
	}
	pr, round, _, err := st.AddPR(store.PR{Repo: p.Repo, Number: p.Number, URL: p.URL, Title: p.Title, Author: p.Author},
		p.HeadSHA, p.BaseSHA)
	if err != nil {
		return 0, err
	}
	if _, err := hook(st, store.CleanupCommand, pr); err != nil {
		return 0, err
	}
	_, err = dispatch(st, pr, round.ID, model)
	return round.ID, err
}

func launch(st *store.Store, pr store.PR, model string) (bool, error) {
	list, fallback, err := models(st)
	if err != nil {
		return false, err
	}
	if model == "" {
		model = fallback
	} else if !slices.Contains(list, model) {
		return false, fmt.Errorf("%s is not a model listed in Settings", model)
	}
	if ran, err := hook(st, store.SessionCommand, pr); ran && err == nil {
		return true, nil
	}
	repos, err := st.Repos()
	if err != nil {
		return false, err
	}
	at := slices.IndexFunc(repos, func(r store.Repo) bool { return r.Name == pr.Repo })
	if at < 0 {
		return false, fmt.Errorf("%s has no folder set. Add the repository in Settings", pr.Repo)
	}
	prompt, err := reviewPrompt(st, pr, repos[at])
	if err != nil {
		return false, err
	}
	ran, err := hook(st, store.DispatchCommand, pr, "CRC_DIR="+repos[at].Dir, "CRC_PROMPT="+prompt, "CRC_MODEL="+model)
	if err == nil && !ran {
		err = errors.New("no dispatch command is set. Add one in Settings")
	}
	return false, err
}

// hook runs one of the user's shell commands for pr, and reports false when none is set.
// The PR reaches the command as environment variables, never spliced into the shell text.
func hook(st *store.Store, setting string, pr store.PR, env ...string) (bool, error) {
	cmdline, err := st.Setting(setting)
	if err != nil || cmdline == "" {
		return false, err
	}
	owner, repo, _ := strings.Cut(pr.Repo, "/")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	cmd.Env = append(append(os.Environ(), "CRC_URL="+pr.URL, "CRC_OWNER="+owner, "CRC_REPO="+repo,
		"CRC_NUMBER="+strconv.Itoa(pr.Number)), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		if line == "" {
			line = err.Error()
		}
		return true, fmt.Errorf("the %s failed: %s", strings.ReplaceAll(setting, "_", " "), line)
	}
	return true, nil
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
	}
	return id, err == nil
}

// trusted admits a write only from the page's own htmx on this machine. Writes can run the
// dispatch command, so two doors are shut: a form on another site cannot set HX-Request
// without a CORS preflight this server never answers, and a rebound DNS name fails the Host check.
// Ceiling: serving on a non-loopback address makes the page read-only.
func trusted(w http.ResponseWriter, r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if r.Header.Get("HX-Request") == "" || !slices.Contains([]string{"127.0.0.1", "localhost", "::1"}, host) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func mutation(w http.ResponseWriter, r *http.Request, field string, allowed ...string) (int64, bool) {
	if !trusted(w, r) {
		return 0, false
	}
	if !slices.Contains(allowed, r.FormValue(field)) {
		http.Error(w, "bad "+field, http.StatusBadRequest)
		return 0, false
	}
	return pathID(w, r)
}

func renderRound(w http.ResponseWriter, st *store.Store, id int64, notice string) {
	round, pr, err := st.Round(id)
	if err != nil {
		fail(w, err)
		return
	}
	runs, err := st.Runs(id)
	if err != nil {
		fail(w, err)
		return
	}
	findings, err := st.Findings(id)
	if err != nil {
		fail(w, err)
		return
	}
	rounds, err := st.Rounds(pr.ID)
	if err != nil {
		fail(w, err)
		return
	}
	list, fallback, err := models(st)
	if err != nil {
		fail(w, err)
		return
	}
	groups := []group{{Ruling: "carried"}, {Ruling: "confirmed"}, {Ruling: "uncertain"}, {Ruling: "pending"}, {Ruling: "refuted"}}
	for _, f := range findings {
		if f.CarriedFrom != 0 {
			groups[0].Findings = append(groups[0].Findings, f)
			continue
		}
		for i := range groups {
			if groups[i].Ruling == f.Ruling {
				groups[i].Findings = append(groups[i].Findings, f)
			}
		}
	}
	kept, undecided := store.Counts(findings)
	render(w, "round", map[string]any{
		"PR": pr, "Round": round, "Rounds": rounds, "Runs": runs, "Groups": groups,
		"Total": len(findings), "Live": pr.State == "reviewing",
		"Verdict": store.Verdict(findings, round.VerdictOverride), "Kept": kept, "Undecided": undecided,
		"CanDispatch": pr.State == "re-review-needed" || len(runs) == 0, "Notice": notice,
		"Models": list, "ReviewModel": fallback,
	})
}

func fail(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := pages[name].ExecuteTemplate(&buf, "layout", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}
