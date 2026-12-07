// Package httpx holds the response handling the outbound HTTP clients share.
package httpx

import (
	"io"
	"strings"
)

// IsSuccess reports whether status is a 2xx status code.
func IsSuccess(status int) bool {
	return status >= 200 && status < 300
}

// Message reads at most limit bytes of body and returns them trimmed, for an
// error message. A body that cannot be read gives what was read before.
func Message(body io.Reader, limit int64) string {
	if body == nil {
		return ""
	}

	msg, _ := io.ReadAll(io.LimitReader(body, limit))

	return strings.TrimSpace(string(msg))
}

// Drain reads and discards at most limit bytes of body, so that the
// connection can be reused.
func Drain(body io.Reader, limit int64) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, limit))
}
