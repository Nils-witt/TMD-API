// Package pongo2tpl renders export templates written in the pongo2
// (Jinja-like) template language. Templates are self-contained: the tags
// that load other templates or files are banned and no loader resolves
// any path, so a template reads nothing but the data it is given.
// Output is HTML-escaped unless a template marks a value safe.
package pongo2tpl

import (
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"strings"
	"sync"

	"github.com/flosch/pongo2/v6"
)

// errNoLoading is returned for any template a template tries to load.
var errNoLoading = errors.New("templates cannot load other templates or files")

// bannedTags are the tags that read other templates or files.
var bannedTags = []string{"extends", "include", "import", "ssi"}

// replaceFilters makes the line break filters escape their input and
// mark only their output safe: the built-in ones return the input's HTML
// unescaped and their own tags escaped.
var replaceFilters = sync.OnceValue(func() error {
	return errors.Join(
		pongo2.ReplaceFilter("linebreaksbr", filterLinebreaksbr),
		pongo2.ReplaceFilter("linebreaks", filterLinebreaks),
	)
})

// Renderer compiles and renders template sources.
type Renderer struct {
	set *pongo2.TemplateSet
}

// New returns a renderer of self-contained templates.
func New() (*Renderer, error) {
	if err := replaceFilters(); err != nil {
		return nil, fmt.Errorf("replace filters: %w", err)
	}

	set := pongo2.NewSet("export", noLoader{})

	for _, tag := range bannedTags {
		if err := set.BanTag(tag); err != nil {
			return nil, fmt.Errorf("ban tag %s: %w", tag, err)
		}
	}

	return &Renderer{set: set}, nil
}

// Check returns an error describing where src fails to compile, nil if
// it compiles.
func (r *Renderer) Check(src string) (err error) {
	defer recoverError(&err)

	_, err = r.set.FromString(src)

	return describe(err)
}

// Render renders src with the variables of data. A variable that is a
// func(string) (template.HTML, error) is a function whose HTML the template
// shows unescaped.
func (r *Renderer) Render(src string, data map[string]any) (out string, err error) {
	defer recoverError(&err)

	tpl, err := r.set.FromString(src)
	if err != nil {
		return "", describe(err)
	}

	out, err = tpl.Execute(variables(data))
	if err != nil {
		return "", describe(err)
	}

	return out, nil
}

// variables returns the variables of data for pongo2. A function returning
// template.HTML, such as the report's signature, gives HTML a template shows
// unescaped, as pongo2 escapes any other string.
func variables(data map[string]any) pongo2.Context {
	ctx := make(pongo2.Context, len(data))

	for k, v := range data {
		if fn, ok := v.(func(string) (template.HTML, error)); ok {
			v = func(arg string) (*pongo2.Value, error) {
				h, err := fn(arg)
				if err != nil {
					return nil, err
				}

				return pongo2.AsSafeValue(string(h)), nil
			}
		}

		ctx[k] = v
	}

	return ctx
}

// recoverError turns a panic of the template engine into an error.
func recoverError(err *error) {
	if p := recover(); p != nil {
		*err = fmt.Errorf("template engine failed: %v", p)
	}
}

// describe returns err with the line and column it happened at, if
// known.
func describe(err error) error {
	if err == nil {
		return nil
	}

	var perr *pongo2.Error
	if !errors.As(err, &perr) || perr.OrigError == nil {
		return err
	}

	where := ""
	if perr.Sender != "" {
		where = " (" + perr.Sender + ")"
	}

	if perr.Line > 0 {
		return fmt.Errorf("line %d, column %d%s: %w", perr.Line, perr.Column, where, perr.OrigError)
	}

	return fmt.Errorf("%s%w", trimLeft(where), perr.OrigError)
}

func trimLeft(where string) string {
	if where == "" {
		return ""
	}

	return where[1:] + ": "
}

// noLoader resolves no template path.
type noLoader struct{}

func (noLoader) Abs(_, name string) string { return name }

func (noLoader) Get(string) (io.Reader, error) { return nil, errNoLoading }

// filterLinebreaksbr escapes the input and turns its newlines into <br>.
func filterLinebreaksbr(in, _ *pongo2.Value) (*pongo2.Value, *pongo2.Error) {
	return pongo2.AsSafeValue(strings.ReplaceAll(html.EscapeString(in.String()), "\n", "<br />")), nil
}

// filterLinebreaks escapes the input and makes paragraphs of its blocks
// separated by blank lines, with <br> for the other newlines.
func filterLinebreaks(in, _ *pongo2.Value) (*pongo2.Value, *pongo2.Error) {
	text := strings.TrimSpace(strings.ReplaceAll(in.String(), "\r\n", "\n"))
	if text == "" {
		return pongo2.AsSafeValue(""), nil
	}

	var b strings.Builder

	for para := range strings.SplitSeq(text, "\n\n") {
		if para = strings.Trim(para, "\n"); para == "" {
			continue
		}

		b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(para), "\n", "<br />") + "</p>")
	}

	return pongo2.AsSafeValue(b.String()), nil
}
