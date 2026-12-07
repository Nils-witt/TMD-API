// Package docs serves the OpenAPI specification.
package docs

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"text/template"

	"github.com/gin-gonic/gin"
)

//go:embed openapi.yaml.tmpl
var content embed.FS

// Options are the values rendered into the spec.
type Options struct {
	AuthorizationURL string
	TokenURL         string
	Scopes           []string
	// ProxyAuthHeader documents proxy client-certificate authentication when
	// non-empty.
	ProxyAuthHeader string
}

// SpecPath is where the rendered OpenAPI document is served.
const SpecPath = "/docs/openapi.yaml"

// Handler serves /docs/*.
type Handler struct {
	spec []byte
}

// New renders the spec from opts.
func New(opts Options) (*Handler, error) {
	funcs := template.FuncMap{"json": toJSON}

	spec, err := render("openapi.yaml.tmpl", funcs, opts)
	if err != nil {
		return nil, err
	}

	return &Handler{spec: spec}, nil
}

// Spec returns the rendered OpenAPI document.
func (h *Handler) Spec() []byte {
	return h.spec
}

// Serve handles GET /docs/*filepath. The index redirects to the spec.
func (h *Handler) Serve(c *gin.Context) {
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "no-referrer")

	file := path.Clean("/" + c.Param("filepath"))
	switch file {
	case "/":
		c.Redirect(http.StatusMovedPermanently, SpecPath)
	case "/openapi.yaml":
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", h.spec)
	default:
		c.Status(http.StatusNotFound)
	}
}

func render(name string, funcs template.FuncMap, data any) ([]byte, error) {
	tmpl, err := template.New(name).Funcs(funcs).ParseFS(content, name)
	if err != nil {
		return nil, fmt.Errorf("docs: parsing %s: %w", name, err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("docs: rendering %s: %w", name, err)
	}

	return buf.Bytes(), nil
}

// toJSON encodes v as JSON, which is also valid YAML and JavaScript.
func toJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("docs: encoding template value: %w", err)
	}

	return string(b), nil
}
