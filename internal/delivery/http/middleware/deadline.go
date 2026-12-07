package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Deadline bounds how long reading the request body and writing the response
// of a route may take, counted from when the handler starts. It replaces a
// server-wide ReadTimeout/WriteTimeout, so routes moving large bodies (file
// uploads, PDFs) get longer deadlines than JSON routes. A later Deadline on
// the same request (e.g. on a route after the global one) overrides an
// earlier one; zero disables that deadline.
//
// Writers that cannot set deadlines (such as httptest recorders) are left
// alone.
func Deadline(d time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		var at time.Time
		if d > 0 {
			at = time.Now().Add(d)
		}

		rc := http.NewResponseController(c.Writer)
		_ = rc.SetReadDeadline(at)
		_ = rc.SetWriteDeadline(at)

		c.Next()
	}
}
