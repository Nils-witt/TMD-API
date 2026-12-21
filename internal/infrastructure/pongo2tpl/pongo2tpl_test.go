package pongo2tpl_test

import (
	"errors"
	"html/template"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/infrastructure/pongo2tpl"
)

func newRenderer(t *testing.T) *pongo2tpl.Renderer {
	t.Helper()

	r, err := pongo2tpl.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	return r
}

func TestRender(t *testing.T) {
	t.Parallel()

	r := newRenderer(t)
	at := time.Date(2026, 11, 4, 12, 30, 0, 0, time.UTC)

	out, err := r.Render(
		`<h1>{{ mission.event }}</h1>{% for e in entries %}<p>{{ e.text }} {{ e.at|date:"02.01.2006 15:04" }}</p>{% endfor %}`,
		map[string]any{
			"mission": map[string]any{"event": "Fire"},
			"entries": []map[string]any{{"text": "first", "at": at}, {"text": "second", "at": at}},
		})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	want := "<h1>Fire</h1><p>first 04.11.2026 12:30</p><p>second 04.11.2026 12:30</p>"
	if out != want {
		t.Errorf("Render = %q, want %q", out, want)
	}
}

func TestRenderEscapes(t *testing.T) {
	t.Parallel()

	out, err := newRenderer(t).Render(`{{ v }}|{{ v|safe }}`, map[string]any{"v": "<b>x</b>"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	if want := "&lt;b&gt;x&lt;/b&gt;|<b>x</b>"; out != want {
		t.Errorf("Render = %q, want %q", out, want)
	}
}

func TestRenderHTMLFunctions(t *testing.T) {
	t.Parallel()

	box := func(name string) (template.HTML, error) {
		if name == "missing" {
			return "", errors.New("no such box")
		}

		return template.HTML("<div>" + template.HTMLEscapeString(name) + "</div>"), nil //nolint:gosec // escaped above
	}

	r := newRenderer(t)

	out, err := r.Render(`{{ box("a&b") }}`, map[string]any{"box": box})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	if want := "<div>a&amp;b</div>"; out != want {
		t.Errorf("Render = %q, want %q", out, want)
	}

	if _, err := r.Render(`{{ box("missing") }}`, map[string]any{"box": box}); err == nil || !strings.Contains(err.Error(), "no such box") {
		t.Errorf("Render of a failing function: error = %v, want no such box", err)
	}
}

func TestLoadingTagsAreRejected(t *testing.T) {
	t.Parallel()

	r := newRenderer(t)

	for _, src := range []string{
		`{% extends "base.html" %}`,
		`{% include "/etc/passwd" %}`,
		`{% import "macros.html" m %}`,
		`{% ssi "/etc/passwd" %}`,
	} {
		if err := r.Check(src); err == nil {
			t.Errorf("Check(%q) = nil, want an error", src)
		}

		if _, err := r.Render(src, nil); err == nil {
			t.Errorf("Render(%q) = nil error, want one", src)
		}
	}
}

func TestCheckReportsLine(t *testing.T) {
	t.Parallel()

	r := newRenderer(t)

	if err := r.Check("<p>ok</p>\n{% if x %}"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("Check = %v, want an error on line 2", err)
	}

	if err := r.Check("{% for e in entries %}{{ e }}{% endfor %}"); err != nil {
		t.Errorf("Check of a valid template = %v", err)
	}
}

func TestLinebreaksEscape(t *testing.T) {
	t.Parallel()

	r := newRenderer(t)
	data := map[string]any{"v": "<b>a</b>\nb\n\nc"}

	for src, want := range map[string]string{
		`{{ v|linebreaksbr }}`: "&lt;b&gt;a&lt;/b&gt;<br />b<br /><br />c",
		`{{ v|linebreaks }}`:   "<p>&lt;b&gt;a&lt;/b&gt;<br />b</p><p>c</p>",
	} {
		out, err := r.Render(src, data)
		if err != nil {
			t.Fatalf("Render(%s): %v", src, err)
		}

		if out != want {
			t.Errorf("Render(%s) = %q, want %q", src, out, want)
		}
	}
}
