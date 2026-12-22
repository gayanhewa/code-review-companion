package web

import (
	"bytes"
	"html/template"
	"path"
	"reflect"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"

	"crc/internal/store"
)

var funcs = template.FuncMap{
	"dict":     dict,
	"md":       md,
	"numbered": numbered,
	"blob":     blob,
	"dir":      func(p string) string { return strings.TrimPrefix(path.Dir(p)+"/", "./") },
	"base":     path.Base,
}

func dict(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

var markdown = newMarkdown()

// Review text is full of generics like Task<IList<Row>>. With the raw-HTML parsers left in,
// goldmark reads those as tags and drops them, so they are taken out and "<" stays text.
func newMarkdown() goldmark.Markdown {
	without := func(all []util.PrioritizedValue, drop any) []util.PrioritizedValue {
		var kept []util.PrioritizedValue
		for _, v := range all {
			if reflect.TypeOf(v.Value) != reflect.TypeOf(drop) {
				kept = append(kept, v)
			}
		}
		return kept
	}
	p := parser.NewParser(
		parser.WithBlockParsers(without(parser.DefaultBlockParsers(), parser.NewHTMLBlockParser())...),
		parser.WithInlineParsers(without(parser.DefaultInlineParsers(), parser.NewRawHTMLParser())...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	)
	return goldmark.New(
		goldmark.WithParser(p),
		// No strikethrough: a test filter like Name~Foo|Name~Bar would be struck out.
		goldmark.WithExtensions(extension.Table, extension.Linkify),
		goldmark.WithRendererOptions(html.WithHardWraps()),
	)
}

// md renders agent-written Markdown. goldmark escapes text and refuses script URLs, and
// raw HTML is never parsed, so the result is safe to emit as HTML.
func md(s string) template.HTML {
	var b bytes.Buffer
	if err := markdown.Convert([]byte(s), &b); err != nil {
		return template.HTML(template.HTMLEscapeString(s))
	}
	return template.HTML(b.String())
}

type codeLine struct {
	N    int
	Text string
}

func numbered(snippet string, start int) []codeLine {
	lines := strings.Split(strings.TrimRight(snippet, "\n"), "\n")
	out := make([]codeLine, len(lines))
	for i, l := range lines {
		out[i] = codeLine{start + i, l}
	}
	return out
}

// blob links a finding to its lines on GitHub, at the round's head commit.
func blob(pr store.PR, round store.Round, f store.Finding) string {
	repo, _, _ := strings.Cut(pr.URL, "/pull/")
	u := repo + "/blob/" + round.HeadSHA + "/" + f.File
	if f.LineStart > 0 {
		u += "#L" + strconv.Itoa(f.LineStart)
		if f.LineEnd > f.LineStart {
			u += "-L" + strconv.Itoa(f.LineEnd)
		}
	}
	return u
}
