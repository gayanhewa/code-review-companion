package web

import (
	"bytes"
	"embed"
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"crc/internal/store"
)

//go:embed static templates
var files embed.FS

var pages = map[string]*template.Template{
	"queue": page("queue.html"),
	"round": page("round.html"),
}

func page(name string) *template.Template {
	return template.Must(template.ParseFS(files, "templates/layout.html", "templates/"+name))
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

	mux.HandleFunc("GET /round/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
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
		groups := []group{{Ruling: "confirmed"}, {Ruling: "uncertain"}, {Ruling: "pending"}, {Ruling: "refuted"}}
		for _, f := range findings {
			for i := range groups {
				if groups[i].Ruling == f.Ruling {
					groups[i].Findings = append(groups[i].Findings, f)
				}
			}
		}
		render(w, "round", map[string]any{
			"PR": pr, "Round": round, "Runs": runs, "Groups": groups,
			"Total": len(findings), "Live": pr.State == "reviewing",
		})
	})
	return mux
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
