// Package problem writes RFC 9457 "problem details" error responses.
package problem

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// ContentType is the media type for problem details.
const ContentType = "application/problem+json"

// Details is an RFC 9457 problem details object.
type Details struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
	// Reason is an extension member of TypeSessionEnded: why the session
	// ended.
	Reason string `json:"reason,omitempty"`
}

// Problem types the SPA acts on.
const (
	// TypeSessionRequired: the request needs a functional permission but
	// names no session; the client lets the user choose a user function.
	TypeSessionRequired = "urn:universam:problem:session-required"
	// TypeSessionEnded: the request's session ended (Reason says why); the
	// client lets the user choose a user function again.
	TypeSessionEnded = "urn:universam:problem:session-ended"
	// TypeChatDisabled: the chat is off in the session's scope, so no
	// message can be sent.
	TypeChatDisabled = "urn:universam:problem:chat-disabled"
	// TypeReadOnlyInstance: the instance is a read-only cache; the client
	// changes data at the cloud only.
	TypeReadOnlyInstance = "urn:universam:problem:read-only-instance"
	// TypeNotReplicated: the instance is a read-only cache that does not get
	// the requested kind of data.
	TypeNotReplicated = "urn:universam:problem:not-replicated"
)

// WriteTyped aborts the request with a problem details response of type typ.
func WriteTyped(c *gin.Context, status int, typ, detail, reason string) {
	c.Header("Content-Type", ContentType)
	c.AbortWithStatusJSON(status, Details{
		Type:     typ,
		Title:    http.StatusText(status),
		Status:   status,
		Detail:   detail,
		Instance: c.Request.URL.Path,
		Reason:   reason,
	})
}

// Write aborts the request with a problem details response.
func Write(c *gin.Context, status int, detail string) {
	c.Header("Content-Type", ContentType)
	c.AbortWithStatusJSON(status, Details{
		Type:     "about:blank",
		Title:    http.StatusText(status),
		Status:   status,
		Detail:   detail,
		Instance: c.Request.URL.Path,
	})
}
