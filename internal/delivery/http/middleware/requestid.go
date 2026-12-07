package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/logctx"
)

// RequestIDHeader is the header carrying the request ID.
const RequestIDHeader = "X-Request-ID"

const requestIDKey = "request.id"

var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// RequestID propagates a well-formed incoming X-Request-ID or generates a new one.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if !validRequestID.MatchString(id) {
			id = newID()
		}

		c.Set(requestIDKey, id)
		// Also in the request context, so every log line written while
		// handling the request carries it (logctx.Handler).
		c.Request = c.Request.WithContext(logctx.WithRequestID(c.Request.Context(), id))
		c.Header(RequestIDHeader, id)
		c.Next()
	}
}

// RequestIDFrom returns the request ID set by RequestID.
func RequestIDFrom(c *gin.Context) string {
	return c.GetString(requestIDKey)
}

// requestIDBytes is the number of random bytes in a generated request ID.
const requestIDBytes = 16

func newID() string {
	b := make([]byte, requestIDBytes)
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
}
