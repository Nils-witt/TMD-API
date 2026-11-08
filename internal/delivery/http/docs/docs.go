// Package docs serves the OpenAPI specification and an embedded Swagger UI.
package docs

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"text/template"

	"github.com/gin-gonic/gin"
)

//go:embed openapi.yaml.tmpl swagger-initializer.js.tmpl index.html swaggerui
var content embed.FS

// Options are the values rendered into the spec and the Swagger UI.
type Options struct {
	AuthorizationURL string
	TokenURL         string
	ClientID         string
	Scopes           []string
	// ProxyAuthHeader documents proxy client-certificate authentication when
	// non-empty.
	ProxyAuthHeader string
}

// Handler serves /docs/*.
type Handler struct {
	spec        []byte
	initializer []byte
	index       []byte
	static      http.Handler
}

// New renders the spec and Swagger UI initializer from opts.
func New(opts Options) (*Handler, error) {
	funcs := template.FuncMap{"json": toJSON}

	spec, err := render("openapi.yaml.tmpl", funcs, opts)
	if err != nil {
		return nil, err
	}
	initializer, err := render("swagger-initializer.js.tmpl", funcs, map[string]string{
		"clientId": opts.ClientID,
		"scopes":   strings.Join(opts.Scopes, " "),
	})
	if err != nil {
		return nil, err
	}
	index, err := content.ReadFile("index.html")
	if err != nil {
		return nil, fmt.Errorf("docs: reading index.html: %w", err)
	}
	ui, err := fs.Sub(content, "swaggerui")
	if err != nil {
		return nil, fmt.Errorf("docs: swaggerui fs: %w", err)
	}

	return &Handler{
		spec:        spec,
		initializer: initializer,
		index:       index,
		static:      http.FileServerFS(ui),
	}, nil
}

// Spec returns the rendered OpenAPI document.
func (h *Handler) Spec() []byte {
	return h.spec
}

// Serve handles GET /docs/*filepath.
func (h *Handler) Serve(c *gin.Context) {
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "no-referrer")

	file := path.Clean("/" + c.Param("filepath"))
	switch file {
	case "/", "/index.html":
		c.Data(http.StatusOK, "text/html; charset=utf-8", h.index)
	case "/openapi.yaml":
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", h.spec)
	case "/swagger-initializer.js":
		c.Data(http.StatusOK, "text/javascript; charset=utf-8", h.initializer)
	case "/LICENSE", "/VERSION":
		c.Status(http.StatusNotFound)
	default:
		c.Request.URL.Path = file
		h.static.ServeHTTP(c.Writer, c.Request)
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
