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
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"crc/internal/gh"
	"crc/internal/store"
)

//go:embed static templates
var files embed.FS

var fetch = gh.Fetch

var pages = map[string]*template.Template{
	"queue":    page("queue.html"),
	"round":    page("round.html"),
	"settings": page("settings.html"),
}

func page(name string) *template.Template {
	return template.Must(template.New("").Funcs(template.FuncMap{"dict": dict}).
		ParseFS(files, "templates/layout.html", "templates/"+name))
}

func dict(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

type group struct {
	Ruling   string
	Findings []store.Finding
}

func Handler(st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(files))

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		q, err := st.Queue()
		if err != nil {
			fail(w, err)
			return
		}
		render(w, "queue", q)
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
			if err = dispatch(st, pr); err != nil {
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
		notice := "Review dispatched to a terminal session."
		if err := dispatch(st, pr); err != nil {
			notice = "Not dispatched: " + err.Error()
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

	settings := func(w http.ResponseWriter, notice string) {
		cmd, err := st.Setting(store.DispatchCommand)
		if err != nil {
			fail(w, err)
			return
		}
		render(w, "settings", map[string]any{"DispatchCommand": cmd, "Notice": notice})
	}
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) { settings(w, "") })
	mux.HandleFunc("POST /settings", func(w http.ResponseWriter, r *http.Request) {
		if !trusted(w, r) {
			return
		}
		if err := st.SetSetting(store.DispatchCommand, strings.TrimSpace(r.FormValue("dispatch_command"))); err != nil {
			fail(w, err)
			return
		}
		settings(w, "Saved.")
	})
	return mux
}

// dispatch runs the user's dispatch command to start a review of pr in a terminal session.
// The PR reaches the command as environment variables, never spliced into the shell text.
func dispatch(st *store.Store, pr store.PR) error {
	cmdline, err := st.Setting(store.DispatchCommand)
	if err != nil {
		return err
	}
	if cmdline == "" {
		return errors.New("no dispatch command is set. Add one in Settings")
	}
	owner, repo, _ := strings.Cut(pr.Repo, "/")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	cmd.Env = append(os.Environ(), "CRC_URL="+pr.URL, "CRC_OWNER="+owner, "CRC_REPO="+repo, "CRC_NUMBER="+strconv.Itoa(pr.Number))
	out, err := cmd.CombinedOutput()
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		if line == "" {
			line = err.Error()
		}
		return fmt.Errorf("the dispatch command failed: %s", line)
	}
	return nil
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
