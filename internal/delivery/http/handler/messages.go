package handler

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MessageFunctionResponse names a user function of a message.
type MessageFunctionResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MessageTransmissionWayResponse names the transmission way of a message.
type MessageTransmissionWayResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MessageReceiverResponse is a To or CC receiver of a message.
type MessageReceiverResponse struct {
	Kind     string                  `json:"kind"`
	Function MessageFunctionResponse `json:"function"`
	// AcknowledgedAt and AcknowledgedBy are null until a To receiver
	// acknowledged the message.
	AcknowledgedAt *string `json:"acknowledged_at"`
	AcknowledgedBy *string `json:"acknowledged_by"`
}

// MessageAcknowledgementsResponse counts the To receivers that acknowledged
// a message.
type MessageAcknowledgementsResponse struct {
	Acknowledged int `json:"acknowledged"`
	Total        int `json:"total"`
}

// MessageSenderResponse is who sent a message: a function (kind
// "function", id and name) or a mail's From (kind "email", name and
// address; id null).
type MessageSenderResponse struct {
	Kind string `json:"kind"`
	// ID is the sender function, null for a mail.
	ID *string `json:"id"`
	// Name is the function's name, or the mail's From name ("" without
	// one).
	Name string `json:"name"`
	// Address is the mail's From address, null for a function.
	Address *string `json:"address"`
}

// MessageFileResponse is an attachment of a message.
type MessageFileResponse struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

// MessageResponse is the JSON representation of a message.
type MessageResponse struct {
	ID string `json:"id"`
	// Scope is null for Global.
	Scope  *string               `json:"scope"`
	Sender MessageSenderResponse `json:"sender"`
	// Subject is a mail's subject, null for chat messages.
	Subject  *string  `json:"subject"`
	Priority int      `json:"priority"`
	Text     string   `json:"text"`
	Tags     []string `json:"tags"`
	// TransmissionWay is null for none; its name is kept after it is
	// deleted.
	TransmissionWay *MessageTransmissionWayResponse `json:"transmission_way"`
	// Origin is where the message came from, as free text; null for none.
	Origin    *string                   `json:"origin"`
	Receivers []MessageReceiverResponse `json:"receivers"`
	// Files are the attachments, in the order sent (or in the mail).
	Files []MessageFileResponse `json:"files"`
	// HasEmail tells that the .eml the message was imported from can be
	// downloaded.
	HasEmail bool `json:"has_email"`
	// Acknowledged is true once every To receiver acknowledged.
	Acknowledged     bool                            `json:"acknowledged"`
	Acknowledgements MessageAcknowledgementsResponse `json:"acknowledgements"`
	MetaResponse
}

// MessageReceiverOptionResponse is a function messages can be addressed to.
type MessageReceiverOptionResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	AlwaysCC bool   `json:"always_cc"`
}

// MessagesHandler serves the /api/v1/messages and
// /api/v1/message-receivers routes.
type MessagesHandler struct {
	messages  MessageService
	maxUpload int64
}

// NewMessagesHandler creates a MessagesHandler that accepts request bodies
// of up to maxUpload bytes when sending a message with files.
func NewMessagesHandler(messages MessageService, maxUpload int64) *MessagesHandler {
	return &MessagesHandler{messages: messages, maxUpload: maxUpload}
}

// List returns a page of messages (box, tag, unacknowledged, before, limit).
func (h *MessagesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}
	unack, ok := parseBool(c, "unacknowledged")
	if !ok {
		return
	}
	list, next, err := h.messages.List(c.Request.Context(), usecase.MessageQuery{
		Box: domain.MessageBox(c.Query("box")), TagID: c.Query("tag"), Unacknowledged: unack, Page: p,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]MessageResponse, 0, len(list))
	for _, m := range list {
		resp = append(resp, toMessageResponse(m))
	}
	writeList(c, "messages", resp, next)
}

// Get returns the message with the id path parameter.
func (h *MessagesHandler) Get(c *gin.Context) {
	m, err := h.messages.Get(c.Request.Context(), c.Param("id"))
	h.write(c, m, err)
}

// Create sends a message ({to, cc, priority, text, tags, transmission_way,
// origin}), from a JSON body or a multipart/form-data body with a "message"
// JSON part and one "files" part per attachment.
func (h *MessagesHandler) Create(c *gin.Context) {
	d, uploads, cleanup := readBodyWithFiles(c, h.maxUpload, "message")
	defer cleanup()
	if d == nil {
		return
	}
	to := requiredField[[]string](d, "to")
	cc := field[[]string](d, "cc")
	priority := requiredField[int](d, "priority")
	text := requiredField[string](d, "text")
	tags := field[[]string](d, "tags")
	way := nullableID(field[*string](d, "transmission_way"))
	origin := field[*string](d, "origin")
	if !d.finish(c) {
		return
	}
	files := make([]usecase.MessageUpload, 0, len(uploads))
	var opened []io.Closer
	defer func() {
		for _, f := range opened {
			_ = f.Close()
		}
	}()
	for i, fh := range uploads {
		f, err := fh.Open()
		if err != nil {
			internalError(c, fmt.Errorf("opening upload %d: %w", i, err))
			return
		}
		opened = append(opened, f)
		files = append(files, usecase.MessageUpload{Name: fh.Filename, Content: f})
	}
	m, err := h.messages.Create(c.Request.Context(), usecase.MessageDraft{
		To: to.Value, CC: cc.Value, Priority: priority.Value, Text: text.Value, TagIDs: tags.Value,
		TransmissionWayID: way.Value,
		Origin:            deref(origin.Value),
		Files:             files,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/messages/"+m.ID, toMessageResponse(m))
}

// Patch changes the tags of a message ({tags}), its only mutable field.
func (h *MessagesHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}
	tags := field[[]string](d, "tags")
	if !d.finish(c) {
		return
	}
	if !tags.Set {
		h.Get(c)
		return
	}
	m, err := h.messages.UpdateTags(c.Request.Context(), c.Param("id"), tags.Value)
	h.write(c, m, err)
}

// Acknowledge acknowledges the message for the session's function.
func (h *MessagesHandler) Acknowledge(c *gin.Context) {
	m, err := h.messages.Acknowledge(c.Request.Context(), c.Param("id"))
	h.write(c, m, err)
}

// File downloads an attachment of a message the caller may read.
func (h *MessagesHandler) File(c *gin.Context) {
	f, content, err := h.messages.OpenFile(c.Request.Context(), c.Param("id"), c.Param("fid"))
	if err != nil {
		writeError(c, err)
		return
	}
	defer func() { _ = content.Close() }()
	ct := f.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	serveDownload(c, ct, f.Filename, f.Digest, time.Time{}, content)
}

// Email downloads the .eml a message the caller may read was imported from.
func (h *MessagesHandler) Email(c *gin.Context) {
	e, content, err := h.messages.OpenEmail(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	defer func() { _ = content.Close() }()
	serveDownload(c, "message/rfc822", "message-"+c.Param("id")+".eml", e.RawDigest, e.CreatedAt, content)
}

// Receivers lists the functions messages can be addressed to.
func (h *MessagesHandler) Receivers(c *gin.Context) {
	list, err := h.messages.Receivers(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]MessageReceiverOptionResponse, 0, len(list))
	for _, r := range list {
		resp = append(resp, MessageReceiverOptionResponse{ID: r.ID, Name: r.Name, AlwaysCC: r.AlwaysCC})
	}
	c.JSON(http.StatusOK, gin.H{"receivers": resp})
}

func (h *MessagesHandler) write(c *gin.Context, m domain.Message, err error) {
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toMessageResponse(m))
}

func toMessageResponse(m domain.Message) MessageResponse {
	tags := m.TagIDs
	if tags == nil {
		tags = []string{}
	}
	receivers := make([]MessageReceiverResponse, len(m.Receivers))
	for i, r := range m.Receivers {
		receivers[i] = MessageReceiverResponse{
			Kind: string(r.Kind), Function: MessageFunctionResponse{ID: r.FunctionID, Name: r.FunctionName},
		}
		if r.AcknowledgedAt != nil {
			at := formatTime(*r.AcknowledgedAt)
			by := r.AcknowledgedBy
			receivers[i].AcknowledgedAt, receivers[i].AcknowledgedBy = &at, &by
		}
	}
	var way *MessageTransmissionWayResponse
	if m.TransmissionWayID != "" {
		way = &MessageTransmissionWayResponse{ID: m.TransmissionWayID, Name: m.TransmissionWayName}
	}
	acked, total := m.Acknowledgements()
	sender := MessageSenderResponse{Kind: string(domain.MessageFromFunction), ID: optionalString(m.SenderFunctionID), Name: m.SenderFunctionName}
	if m.SenderKind == domain.MessageFromEmail {
		sender = MessageSenderResponse{Kind: string(domain.MessageFromEmail), Name: m.SenderFunctionName, Address: optionalString(m.SenderAddress)}
	}
	files := make([]MessageFileResponse, len(m.Files))
	for i, f := range m.Files {
		files[i] = MessageFileResponse{ID: f.ID, Filename: f.Filename, ContentType: f.ContentType, Size: f.Size}
	}
	return MessageResponse{
		ID: m.ID, Scope: optionalID(m.ScopeID), Sender: sender, Subject: optionalString(m.Subject),
		Priority: m.Priority, Text: m.Text, Tags: tags, TransmissionWay: way,
		Origin: optionalString(m.Origin), Receivers: receivers, Files: files, HasEmail: m.HasEmail,
		Acknowledged: m.Acknowledged(), Acknowledgements: MessageAcknowledgementsResponse{Acknowledged: acked, Total: total},
		MetaResponse: toMetaResponse(m.Meta),
	}
}

// MessageTagResponse is the JSON representation of a message tag.
type MessageTagResponse struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
	// Global tags are offered in every scope; Scope is null for them and
	// for the Global scope's tags.
	Global  bool    `json:"global"`
	Scope   *string `json:"scope"`
	Deleted bool    `json:"deleted"`
	MetaResponse
}

// MessageTagsHandler serves the /api/v1/message-tags routes.
type MessageTagsHandler struct {
	tags     MessageTagService
	identity IdentityService
}

// NewMessageTagsHandler creates a MessageTagsHandler; identity tells who is
// an admin (global tags).
func NewMessageTagsHandler(tags MessageTagService, identity IdentityService) *MessageTagsHandler {
	return &MessageTagsHandler{tags: tags, identity: identity}
}

func (h *MessageTagsHandler) isAdmin(c *gin.Context) bool {
	p, _ := middleware.PrincipalFrom(c)
	return h.identity.IsAdmin(p)
}

// List returns the global tags and the session scope's (deleted=true: with
// the deleted ones).
func (h *MessageTagsHandler) List(c *gin.Context) {
	deleted, ok := parseBool(c, "deleted")
	if !ok {
		return
	}
	list, err := h.tags.List(c.Request.Context(), h.isAdmin(c), deleted)
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]MessageTagResponse, 0, len(list))
	for _, t := range list {
		resp = append(resp, toMessageTagResponse(t))
	}
	c.JSON(http.StatusOK, gin.H{"message_tags": resp})
}

// Create adds a tag ({name, color, global}).
func (h *MessageTagsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	name := requiredField[string](d, "name")
	color := requiredField[string](d, "color")
	global := field[bool](d, "global")
	if !d.finish(c) {
		return
	}
	t, err := h.tags.Create(c.Request.Context(), h.isAdmin(c), domain.MessageTag{Name: name.Value, Color: color.Value, Global: global.Value})
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/message-tags/"+t.ID, toMessageTagResponse(t))
}

// Patch renames or recolors a tag.
func (h *MessageTagsHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}
	p := usecase.MessageTagPatch{Name: field[string](d, "name"), Color: field[string](d, "color")}
	if !d.finish(c, "global", "scope", "deleted") {
		return
	}
	t, err := h.tags.Update(c.Request.Context(), h.isAdmin(c), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toMessageTagResponse(t))
}

// Delete soft-deletes a tag.
func (h *MessageTagsHandler) Delete(c *gin.Context) {
	if err := h.tags.Delete(c.Request.Context(), h.isAdmin(c), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func toMessageTagResponse(t domain.MessageTag) MessageTagResponse {
	return MessageTagResponse{
		ID: t.ID, Name: t.Name, Color: t.Color, Global: t.Global, Scope: optionalID(t.ScopeID), Deleted: t.Deleted,
		MetaResponse: toMetaResponse(t.Meta),
	}
}

// MessageSettingsResponse is the JSON representation of the message
// settings.
type MessageSettingsResponse struct {
	PriorityLabels    []string `json:"priority_labels"`
	GlobalChatEnabled bool     `json:"global_chat_enabled"`
	*MetaResponse
}

func (r MessageSettingsResponse) etag() string {
	if r.MetaResponse == nil {
		return ""
	}
	return r.MetaResponse.etag()
}

// MessageSettingsHandler serves the /api/v1/message-settings routes.
type MessageSettingsHandler struct {
	settings MessageSettingsService
}

// NewMessageSettingsHandler creates a MessageSettingsHandler.
func NewMessageSettingsHandler(settings MessageSettingsService) *MessageSettingsHandler {
	return &MessageSettingsHandler{settings: settings}
}

// Get returns the message settings.
func (h *MessageSettingsHandler) Get(c *gin.Context) {
	m, err := h.settings.Get(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toMessageSettingsResponse(m))
}

// Replace (PUT) replaces the message settings.
func (h *MessageSettingsHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}
	p := usecase.MessageSettingsPatch{
		PriorityLabels:    field[[]string](d, "priority_labels"),
		GlobalChatEnabled: field[bool](d, "global_chat_enabled"),
	}
	if !d.finish(c) {
		return
	}
	m, err := h.settings.Update(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toMessageSettingsResponse(m))
}

func toMessageSettingsResponse(m domain.MessageSettings) MessageSettingsResponse {
	out := MessageSettingsResponse{PriorityLabels: m.PriorityLabels, GlobalChatEnabled: m.GlobalChatEnabled}
	if out.PriorityLabels == nil {
		out.PriorityLabels = []string{}
	}
	if !m.CreatedAt.IsZero() {
		meta := toMetaResponse(m.Meta)
		out.MetaResponse = &meta
	}
	return out
}
