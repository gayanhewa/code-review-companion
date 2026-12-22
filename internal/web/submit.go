package web

import (
	"net/http"
	"strconv"
	"strings"

	"crc/internal/gh"
	"crc/internal/store"
)

var submitReview = gh.SubmitReview

var events = map[string]string{"changes": "REQUEST_CHANGES", "approve": "APPROVE", "comment": "COMMENT"}

var labels = map[string]string{
	"blocker": "issue (blocking)", "should-fix": "suggestion (blocking)",
	"question": "question (non-blocking)", "nit": "nit",
}

type draft struct {
	store.Finding
	Body string
}

func draftOf(f store.Finding) string {
	s := "**" + labels[f.Severity] + ":** " + f.Claim
	if f.Suggestion != "" {
		s += "\n\n" + f.Suggestion
	}
	return s
}

// renderSubmit shows the review as it will go to GitHub. With a form, it keeps what the user typed.
func renderSubmit(w http.ResponseWriter, r *http.Request, st *store.Store, id int64, problem string) {
	round, pr, err := st.Round(id)
	if err != nil {
		fail(w, err)
		return
	}
	findings, err := st.Findings(id)
	if err != nil {
		fail(w, err)
		return
	}
	typed := r.Method == http.MethodPost
	verdict, body := store.Verdict(findings, round.VerdictOverride), ""
	if typed {
		verdict, body = r.FormValue("verdict"), r.FormValue("body")
	}
	var inline []draft
	for _, f := range findings {
		if f.Decision != "keep" {
			continue
		}
		text := draftOf(f)
		// A finding with no line has nowhere to hang a comment, so it goes in the review body.
		if f.File == "" || f.LineStart == 0 {
			if !typed {
				body += text + "\n\n"
			}
			continue
		}
		if typed {
			text = r.FormValue("comment-" + strconv.FormatInt(f.ID, 10))
		}
		inline = append(inline, draft{f, text})
	}
	_, undecided := store.Counts(findings)
	render(w, "submit", map[string]any{
		"PR": pr, "Round": round, "Verdict": verdict, "Body": strings.TrimSpace(body), "Inline": inline,
		"Undecided": undecided, "Problem": problem,
	})
}

func submit(w http.ResponseWriter, r *http.Request, st *store.Store) {
	id, ok := mutation(w, r, "verdict", "changes", "approve", "comment")
	if !ok {
		return
	}
	round, pr, err := st.Round(id)
	if err != nil {
		fail(w, err)
		return
	}
	findings, err := st.Findings(id)
	if err != nil {
		fail(w, err)
		return
	}
	var comments []gh.Comment
	for _, f := range findings {
		text := strings.TrimSpace(r.FormValue("comment-" + strconv.FormatInt(f.ID, 10)))
		if f.Decision != "keep" || f.File == "" || f.LineStart == 0 || text == "" {
			continue
		}
		c := gh.Comment{Path: f.File, Line: f.LineStart, Side: "RIGHT", Body: text}
		if f.LineEnd > f.LineStart {
			c.StartLine, c.Line = f.LineStart, f.LineEnd
		}
		comments = append(comments, c)
	}
	verdict, body := r.FormValue("verdict"), strings.TrimSpace(r.FormValue("body"))
	if verdict != "approve" && body == "" && len(comments) == 0 {
		renderSubmit(w, r, st, id, "GitHub needs a comment or a review body for this verdict.")
		return
	}
	url, err := submitReview(pr.URL, round.HeadSHA, events[verdict], body, comments)
	if err != nil {
		renderSubmit(w, r, st, id, err.Error())
		return
	}
	if err = st.MarkStaged(id, url); err == nil {
		err = st.SetPRState(pr.ID, "waiting-on-author")
	}
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("HX-Redirect", "/round/"+strconv.FormatInt(id, 10))
}
