package domain

import (
	"errors"
	"slices"
	"time"
)

// ErrChatDisabled means the chat is off in the session's scope: no message
// can be sent there.
var ErrChatDisabled = errors.New("the chat is disabled in this scope")

// Limits of messages and their tags.
const (
	MaxMessageTextLength          = 4000
	MaxMessageSubjectLength       = 500
	MaxMessageOriginLength        = 200
	MaxMessageTagNameLength       = 100
	MaxMessageTags                = 20
	MaxMessageReceivers           = 100
	MaxMessagePriorityLabelLength = 20
	// MaxMessageFiles limits the attachments a function sends with a
	// message; a mail's are not limited.
	MaxMessageFiles = 10
)

// MessageAttachmentTypes are the file extensions (lower case, with the dot)
// a function may attach to a message, each with the media type its content
// must have and is served as.
var MessageAttachmentTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".pdf":  "application/pdf",
}

// Message priorities: I (highest) to IV, stored as 1 to 4.
const (
	MessagePriorityHighest = 1
	MessagePriorityLowest  = 4
)

// DefaultMessagePriorityLabels are the labels of the priorities 1-4 until
// the admin changes them.
var DefaultMessagePriorityLabels = []string{"I", "II", "III", "IV"}

// MessageReceiverKind tells how a function receives a message.
type MessageReceiverKind string

// The receiver kinds. A To receiver acknowledges the message; a CC receiver
// gets it for information only.
const (
	MessageTo MessageReceiverKind = "to"
	MessageCC MessageReceiverKind = "cc"
)

// MessageSenderKind tells who sent a message.
type MessageSenderKind string

// The sender kinds.
const (
	// MessageFromFunction is a message written by a session's function.
	MessageFromFunction MessageSenderKind = "function"
	// MessageFromEmail is a mail fetched from an IMAP account; it has no
	// sender function.
	MessageFromEmail MessageSenderKind = "email"
)

// Message is a chat message written within a mission scope from the
// sender's session function, or imported from a mail, to the receiving
// functions. Text, sender, receivers and priority never change; the tags
// may, and each To receiver acknowledges it once.
type Message struct {
	ID string
	// ScopeID is the scope of the sender's session (or of the IMAP account),
	// empty for Global.
	ScopeID    string
	SenderKind MessageSenderKind
	// SenderFunctionID is the sender's session function (a UUID or
	// AllPermissionsFunctionID), empty for a mail. SenderFunctionName is its
	// name when sent, or a mail's From name (empty without one). The sending
	// user is Meta.CreatedBy.
	SenderFunctionID   string
	SenderFunctionName string
	// SenderAddress is a mail's From address, empty for a function.
	SenderAddress string
	// Priority is 1 (I, highest) to 4 (IV).
	Priority int
	// Subject is a mail's subject, empty for chat messages.
	Subject string
	Text    string
	// TagIDs are the message's tags (global or of its scope), in the order
	// given, without duplicates.
	TagIDs []string
	// TransmissionWayID is the way the message was transmitted besides the
	// chat (a CatalogTransmissionWays entry), empty for none;
	// TransmissionWayName is its name, kept after it is deleted.
	TransmissionWayID   string
	TransmissionWayName string
	// Origin is where the message came from, as free text; empty for none.
	Origin string
	// Receivers are the To receivers, then the CC receivers, each in the
	// order given.
	Receivers []MessageReceiver
	// Files are the attachments, in the order sent (or in the mail).
	Files []MessageFile
	// HasEmail tells that the message was imported from a mail whose raw
	// .eml is kept.
	HasEmail bool
	Meta
}

// MessageFile is an attachment of a message, its content in the blob store.
type MessageFile struct {
	ID          string
	Filename    string
	ContentType string
	Digest      string
	Size        int64
}

// File returns the file of m with the id.
func (m Message) File(id string) (MessageFile, bool) {
	i := slices.IndexFunc(m.Files, func(f MessageFile) bool { return f.ID == id })
	if i < 0 {
		return MessageFile{}, false
	}
	return m.Files[i], true
}

// MessageReceiver is a function a message is addressed to.
type MessageReceiver struct {
	FunctionID string
	// FunctionName is the function's name when the message was sent.
	FunctionName string
	Kind         MessageReceiverKind
	// AcknowledgedAt and AcknowledgedBy (the username) are set once a To
	// receiver acknowledged the message.
	AcknowledgedAt *time.Time
	AcknowledgedBy string
}

// Receiver returns the receiver of m that is the function id.
func (m Message) Receiver(functionID string) (MessageReceiver, bool) {
	i := slices.IndexFunc(m.Receivers, func(r MessageReceiver) bool { return r.FunctionID == functionID })
	if i < 0 {
		return MessageReceiver{}, false
	}
	return m.Receivers[i], true
}

// Acknowledgements returns how many To receivers have acknowledged m, of
// how many.
func (m Message) Acknowledgements() (acknowledged, total int) {
	for _, r := range m.Receivers {
		if r.Kind != MessageTo {
			continue
		}
		total++
		if r.AcknowledgedAt != nil {
			acknowledged++
		}
	}
	return acknowledged, total
}

// Acknowledged reports whether every To receiver acknowledged m.
func (m Message) Acknowledged() bool {
	a, t := m.Acknowledgements()
	return a == t
}

// VisibleTo reports whether the function functionID sent or receives m.
func (m Message) VisibleTo(functionID string) bool {
	if m.SenderKind != MessageFromEmail && m.SenderFunctionID == functionID {
		return true
	}
	_, ok := m.Receiver(functionID)
	return ok
}

// MessageBox selects the messages listed for a session's function.
type MessageBox string

// The message boxes.
const (
	// MessageInbox lists the messages the function receives (To or CC).
	MessageInbox MessageBox = "inbox"
	// MessageSent lists the messages the function sent.
	MessageSent MessageBox = "sent"
	// MessageAll lists every message of the scope.
	MessageAll MessageBox = "all"
)

// MessageFilter selects messages of one scope.
type MessageFilter struct {
	// Scope is a scope's ID or MissionScopeGlobal.
	Scope string
	Box   MessageBox
	// FunctionID is the session's function the box refers to.
	FunctionID string
	// TagID, if set, keeps the messages with that tag.
	TagID string
	// Unacknowledged keeps the messages FunctionID is a To receiver of and
	// has not acknowledged.
	Unacknowledged bool
	Page
}

// MessageTag is a tag messages can be given. A global tag is offered in
// every scope and changed by admins only; a scope tag belongs to ScopeID
// (empty for Global). Names are unique case-insensitively among the active
// global tags, and among each scope's.
type MessageTag struct {
	ID   string
	Name string
	// Color is "#rrggbb", lower case.
	Color   string
	Global  bool
	ScopeID string
	// Deleted tells that the tag was deleted; messages keep showing it.
	Deleted bool
	Meta
}

// MessageSettings are the admin's settings of the chat.
type MessageSettings struct {
	// PriorityLabels are the display labels of the priorities 1-4.
	PriorityLabels []string
	// GlobalChatEnabled turns the chat on in the implicit Global scope,
	// which has no scope row of its own.
	GlobalChatEnabled bool
	Meta
}

// MessageReceiverOption is a function that can be addressed, for the
// compose form.
type MessageReceiverOption struct {
	ID   string
	Name string
	// AlwaysCC tells that every message gets the function as CC.
	AlwaysCC bool
}
