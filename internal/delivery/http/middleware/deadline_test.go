package middleware_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
)

func newDeadlineServer(t *testing.T, global, route time.Duration) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.Deadline(global))
	r.POST("/", middleware.Deadline(route), func(c *gin.Context) {
		if _, err := io.ReadAll(c.Request.Body); err != nil {
			c.String(http.StatusRequestTimeout, err.Error())
			return
		}

		c.String(http.StatusOK, "ok")
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return srv
}

// postSlowly posts a body whose second byte arrives after delay, like a slow
// upload. The error is a transport error: the server may close the
// connection once its deadline passes.
func postSlowly(t *testing.T, url string, delay time.Duration) (int, error) {
	t.Helper()

	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("a"))

		time.Sleep(delay)

		_, _ = pw.Write([]byte("b"))
		_ = pw.Close()
	}()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, pr)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}

	_ = resp.Body.Close()

	return resp.StatusCode, nil
}

func TestDeadline_RouteOverridesGlobal(t *testing.T) {
	t.Parallel()
	// The global deadline would cut the slow body off; the route's longer
	// one lets it through.
	srv := newDeadlineServer(t, 50*time.Millisecond, 5*time.Second)
	if code, err := postSlowly(t, srv.URL, 200*time.Millisecond); err != nil || code != http.StatusOK {
		t.Fatalf("got %d, %v", code, err)
	}
}

func TestDeadline_CutsOffSlowBody(t *testing.T) {
	t.Parallel()
	srv := newDeadlineServer(t, 5*time.Second, 50*time.Millisecond)

	code, err := postSlowly(t, srv.URL, 300*time.Millisecond)
	if err == nil && code == http.StatusOK {
		t.Fatal("slow body should exceed the route deadline")
	}
}

func TestDeadline_UnsupportedWriter(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/", middleware.Deadline(time.Second), func(c *gin.Context) { c.Status(http.StatusNoContent) })

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d", rec.Code)
	}
}
