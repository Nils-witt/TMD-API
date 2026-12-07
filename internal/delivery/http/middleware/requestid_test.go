package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
)

func TestRequestID(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.RequestID())
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, middleware.RequestIDFrom(c)) })

	tests := map[string]struct {
		in       string
		wantSame bool
	}{
		"propagates valid": {in: "abc-123", wantSame: true},
		"generates":        {in: "", wantSame: false},
		"replaces invalid": {in: "bad id\n" + strings.Repeat("x", 200), wantSame: false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			req.Header.Set(middleware.RequestIDHeader, tc.in)

			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			got := rec.Header().Get(middleware.RequestIDHeader)
			if got == "" || got != rec.Body.String() {
				t.Fatalf("header %q body %q", got, rec.Body.String())
			}

			if (got == tc.in) != tc.wantSame {
				t.Errorf("got %q for input %q", got, tc.in)
			}
		})
	}
}
