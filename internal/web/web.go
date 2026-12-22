package web

import (
	"bytes"
	"embed"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"crc/internal/gh"
	"crc/internal/store"
)

var fetch = gh.Fetch

//go:embed static templates
var files embed.FS

var pages = map[string]*template.Template{
	"queue": page("queue.html"),
	"round": page("round.html"),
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
		if r.Header.Get("HX-Request") == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		p, err := fetch(strings.TrimSpace(r.FormValue("url")))
		var round store.Round
		if err == nil {
			_, round, _, err = st.AddPR(store.PR{Repo: p.Repo, Number: p.Number, URL: p.URL, Title: p.Title, Author: p.Author},
				p.HeadSHA, p.BaseSHA)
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
			renderRound(w, st, id)
		}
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
		renderRound(w, st, f.RoundID)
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
		renderRound(w, st, id)
	})
	return mux
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
	}
	return id, err == nil
}

// mutation admits a write only from the page's own htmx. A form on another site
// cannot set the HX-Request header without a CORS preflight, which this server never answers.
func mutation(w http.ResponseWriter, r *http.Request, field string, allowed ...string) (int64, bool) {
	if r.Header.Get("HX-Request") == "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return 0, false
	}
	if !slices.Contains(allowed, r.FormValue(field)) {
		http.Error(w, "bad "+field, http.StatusBadRequest)
		return 0, false
	}
	return pathID(w, r)
}

func renderRound(w http.ResponseWriter, st *store.Store, id int64) {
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
