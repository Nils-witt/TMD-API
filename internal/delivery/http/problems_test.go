package http_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
)

// TestErrorsAreProblems sends malformed input to every route, as an admin
// and as a regular caller, and checks that every error answer is an
// RFC 9457 problem (application/problem+json) and none a server error.
func TestErrorsAreProblems(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	inputs := []struct {
		name, query, body string
	}{
		{"malformed JSON", "", `{"unterminated`},
		{"wrong JSON type", "", `[1,2]`},
		{"malformed query", "?limit=x&before=nope&page=0&historic=maybe&created_from=never", ""},
	}
	sent := 0

	for _, r := range e.router.Routes() {
		if strings.HasPrefix(r.Path, "/docs") || r.Path == "/api/v1/events" || r.Path == "/api/v1/mcp" {
			// Static files; the WebSocket upgrade; JSON-RPC, whose errors
			// are JSON-RPC errors (its auth failures are problems, see
			// TestMCPAuthentication).
			continue
		}

		path := pathParamRE.ReplaceAllString(r.Path, missingID)

		for _, in := range inputs {
			for _, asAdmin := range []bool{true, false} {
				var body io.Reader

				contentType := ""
				if in.body != "" {
					body, contentType = strings.NewReader(in.body), "application/json"
				}

				rec := e.do(asAdmin, r.Method, path+in.query, contentType, body)
				sent++

				where := r.Method + " " + r.Path + " (" + in.name + ")"
				if rec.Code >= 400 && rec.Header().Get("Content-Type") != problem.ContentType {
					t.Errorf("%s, admin %v: %d with Content-Type %q: %s",
						where, asAdmin, rec.Code, rec.Header().Get("Content-Type"), rec.Body)
				}

				if rec.Code >= 500 && rec.Code != http.StatusServiceUnavailable {
					t.Errorf("%s, admin %v: server error %d: %s", where, asAdmin, rec.Code, rec.Body)
				}
			}
		}
	}

	if sent < 500 {
		t.Fatalf("only %d requests sent", sent)
	}
}
