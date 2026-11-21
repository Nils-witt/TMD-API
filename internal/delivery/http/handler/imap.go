package handler

import (
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// ImapAccountStateResponse is how far an account's import got and how the
// fetching instance reaches its server.
type ImapAccountStateResponse struct {
	Connected      bool    `json:"connected"`
	ConnectedSince *string `json:"connected_since"`
	LastFetchAt    *string `json:"last_fetch_at"`
	// LastError is null after a successful fetch.
	LastError *string `json:"last_error"`
	// BaselineAt is when the account was created, re-enabled or its folder
	// changed: only mail that arrived since is imported.
	BaselineAt string `json:"baseline_at"`
}

// ImapAccountResponse is the JSON representation of an IMAP account. The
// password is never returned; password_set tells whether one is stored.
type ImapAccountResponse struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	TLSMode    string `json:"tls_mode"`
	SkipVerify bool   `json:"skip_verify"`
	Username   string `json:"username"`
	Folder     string `json:"folder"`
	// PollInterval is in seconds.
	PollInterval int `json:"poll_interval"`
	// Scope is null for Global.
	Scope       *string                  `json:"scope"`
	PasswordSet bool                     `json:"password_set"`
	State       ImapAccountStateResponse `json:"state"`
	MetaResponse
}

// ImapTestResponse is the outcome of testing an account's connection.
type ImapTestResponse struct {
	OK bool `json:"ok"`
	// Error is null when the test succeeded.
	Error    *string `json:"error"`
	Messages uint32  `json:"messages"`
	Idle     bool    `json:"idle"`
}

// ImapAccountsHandler serves the /api/v1/imap-accounts routes.
type ImapAccountsHandler struct {
	accounts ImapAccountService
	emails   InboundEmailService
}

// NewImapAccountsHandler creates an ImapAccountsHandler.
func NewImapAccountsHandler(accounts ImapAccountService, emails InboundEmailService) *ImapAccountsHandler {
	return &ImapAccountsHandler{accounts: accounts, emails: emails}
}

// List returns every account by name, unpaged: there are few.
func (h *ImapAccountsHandler) List(c *gin.Context) {
	list, err := h.accounts.List(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]ImapAccountResponse, 0, len(list))
	for _, a := range list {
		resp = append(resp, toImapAccountResponse(a))
	}
	writeList(c, "imap_accounts", resp, "")
}

// Get returns the account with the id path parameter.
func (h *ImapAccountsHandler) Get(c *gin.Context) {
	a, err := h.accounts.Get(c.Request.Context(), c.Param("id"))
	h.write(c, http.StatusOK, a, err)
}

// pollField reads poll_interval (seconds).
func pollField(d *bodyDecoder) usecase.Field[time.Duration] {
	f := field[int](d, "poll_interval")
	return usecase.Field[time.Duration]{Value: time.Duration(f.Value) * time.Second, Set: f.Set}
}

// Create adds an account ({name, enabled, host, port, tls_mode, skip_verify,
// username, folder, poll_interval, scope, password}).
func (h *ImapAccountsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	name := requiredField[string](d, "name")
	host := requiredField[string](d, "host")
	username := requiredField[string](d, "username")
	enabled := field[bool](d, "enabled")
	port := field[int](d, "port")
	tlsMode := field[string](d, "tls_mode")
	skip := field[bool](d, "skip_verify")
	folder := field[string](d, "folder")
	poll := pollField(d)
	scope := nullableID(field[*string](d, "scope"))
	password := field[string](d, "password")
	if !d.finish(c) {
		return
	}
	ctx := c.Request.Context()
	a, err := h.accounts.Create(ctx, domain.ImapAccount{
		Name: name.Value, Enabled: enabled.Value, Host: host.Value, Port: port.Value,
		TLSMode: domain.ImapTLSMode(tlsMode.Value), SkipVerify: skip.Value, Username: username.Value,
		Folder: folder.Value, PollInterval: poll.Value, ScopeID: scope.Value,
	})
	if err == nil && password.Set && password.Value != "" {
		a, err = h.accounts.SetPassword(ctx, a.ID, password.Value)
	}
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/imap-accounts/"+a.ID, toImapAccountResponse(a))
}

// Patch (PATCH) applies a JSON merge patch to the account. The password is
// set with PUT …/password.
func (h *ImapAccountsHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}
	tlsMode := field[string](d, "tls_mode")
	p := usecase.ImapAccountPatch{
		Name:         field[string](d, "name"),
		Enabled:      field[bool](d, "enabled"),
		Host:         field[string](d, "host"),
		Port:         field[int](d, "port"),
		TLSMode:      usecase.Field[domain.ImapTLSMode]{Value: domain.ImapTLSMode(tlsMode.Value), Set: tlsMode.Set},
		SkipVerify:   field[bool](d, "skip_verify"),
		Username:     field[string](d, "username"),
		Folder:       field[string](d, "folder"),
		PollInterval: pollField(d),
		ScopeID:      nullableID(field[*string](d, "scope")),
	}
	if !d.finish(c, "password_set", "state") {
		return
	}
	a, err := h.accounts.Update(c.Request.Context(), c.Param("id"), p)
	h.write(c, http.StatusOK, a, err)
}

// Delete soft-deletes the account with the id path parameter.
func (h *ImapAccountsHandler) Delete(c *gin.Context) {
	if err := h.accounts.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// SetPassword (PUT …/password) stores the account's password ({password}).
func (h *ImapAccountsHandler) SetPassword(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	password := requiredField[string](d, "password")
	if !d.finish(c) {
		return
	}
	a, err := h.accounts.SetPassword(c.Request.Context(), c.Param("id"), password.Value)
	h.write(c, http.StatusOK, a, err)
}

// Test connects to the account, logs in and selects its folder.
func (h *ImapAccountsHandler) Test(c *gin.Context) {
	r, err := h.accounts.Test(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, ImapTestResponse{OK: r.OK, Error: optionalString(r.Error), Messages: r.Messages, Idle: r.CanIdle})
}

// Emails returns a page of the account's mail log (status, before, limit).
func (h *ImapAccountsHandler) Emails(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}
	list, next, err := h.emails.List(c.Request.Context(), domain.InboundEmailFilter{
		AccountID: c.Param("id"), Status: domain.InboundEmailStatus(c.Query("status")), Page: p,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]InboundEmailResponse, 0, len(list))
	for _, e := range list {
		resp = append(resp, toInboundEmailResponse(e))
	}
	writeList(c, "emails", resp, next)
}

// Retry imports a failed or unmatched mail again.
func (h *ImapAccountsHandler) Retry(c *gin.Context) {
	e, err := h.emails.Retry(c.Request.Context(), c.Param("id"), c.Param("eid"))
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toInboundEmailResponse(e))
}

// Raw downloads a logged mail's .eml.
func (h *ImapAccountsHandler) Raw(c *gin.Context) {
	e, content, err := h.emails.OpenRaw(c.Request.Context(), c.Param("id"), c.Param("eid"))
	if err != nil {
		writeError(c, err)
		return
	}
	defer func() { _ = content.Close() }()
	serveDownload(c, "message/rfc822", e.ID+".eml", e.RawDigest, e.CreatedAt, content)
}

func (h *ImapAccountsHandler) write(c *gin.Context, status int, a domain.ImapAccount, err error) {
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, status, toImapAccountResponse(a))
}

func toImapAccountResponse(a domain.ImapAccount) ImapAccountResponse {
	st := ImapAccountStateResponse{
		Connected: a.State.Connected, ConnectedSince: optionalTime(a.State.ConnectedSince),
		LastFetchAt: optionalTime(a.State.LastFetchAt), LastError: optionalString(a.State.LastError),
		BaselineAt: formatTime(a.State.BaselineAt),
	}
	return ImapAccountResponse{
		ID: a.ID, Name: a.Name, Enabled: a.Enabled, Host: a.Host, Port: a.Port, TLSMode: string(a.TLSMode),
		SkipVerify: a.SkipVerify, Username: a.Username, Folder: a.Folder, PollInterval: int(a.PollInterval / time.Second),
		Scope: optionalID(a.ScopeID), PasswordSet: a.PasswordSet, State: st, MetaResponse: toMetaResponse(a.Meta),
	}
}

// InboundEmailResponse is a mail of an account's log.
type InboundEmailResponse struct {
	ID              string   `json:"id"`
	Account         string   `json:"account"`
	MessageIDHeader *string  `json:"message_id_header"`
	FromAddress     *string  `json:"from_address"`
	FromName        *string  `json:"from_name"`
	To              []string `json:"to"`
	Cc              []string `json:"cc"`
	Subject         *string  `json:"subject"`
	SentAt          *string  `json:"sent_at"`
	Size            int64    `json:"size"`
	Status          string   `json:"status"`
	Reason          *string  `json:"reason"`
	UID             uint32   `json:"uid"`
	// Message is the message the mail became, null unless imported.
	Message *string `json:"message"`
	// HasRaw tells whether the .eml is kept (not for a mail too large).
	HasRaw bool `json:"has_raw"`
	// Retryable tells whether the mail can be imported again.
	Retryable bool `json:"retryable"`
	MetaResponse
}

func toInboundEmailResponse(e domain.InboundEmail) InboundEmailResponse {
	return InboundEmailResponse{
		ID: e.ID, Account: e.AccountID, MessageIDHeader: optionalString(e.MessageIDHeader),
		FromAddress: optionalString(e.FromAddress), FromName: optionalString(e.FromName),
		To: nonNilList(e.To), Cc: nonNilList(e.Cc), Subject: optionalString(e.Subject), SentAt: optionalTime(e.SentAt),
		Size: e.Size, Status: string(e.Status), Reason: optionalString(e.Reason), UID: e.UID,
		Message: optionalID(e.MessageID), HasRaw: e.RawDigest != "", Retryable: e.Status.Retryable(),
		MetaResponse: toMetaResponse(e.Meta),
	}
}

func nonNilList(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// serveDownload sends content as an attachment named filename that the
// browser neither sniffs nor runs.
func serveDownload(c *gin.Context, contentType, filename, digest string, modified time.Time, content io.ReadSeeker) {
	hdr := c.Writer.Header()
	hdr.Set("Content-Type", contentType)
	hdr.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if digest != "" {
		hdr.Set("ETag", `"`+digest+`"`)
	}
	http.ServeContent(c.Writer, c.Request, "", modified, content)
}

// FunctionEmailAddressResponse is an email address of a user function.
type FunctionEmailAddressResponse struct {
	ID       string                  `json:"id"`
	Function MessageFunctionResponse `json:"function"`
	Address  string                  `json:"address"`
	MetaResponse
}

// FunctionEmailAddressesHandler serves the /api/v1/function-email-addresses
// routes.
type FunctionEmailAddressesHandler struct {
	addresses FunctionEmailAddressService
}

// NewFunctionEmailAddressesHandler creates a FunctionEmailAddressesHandler.
func NewFunctionEmailAddressesHandler(addresses FunctionEmailAddressService) *FunctionEmailAddressesHandler {
	return &FunctionEmailAddressesHandler{addresses: addresses}
}

// List returns every address by address.
func (h *FunctionEmailAddressesHandler) List(c *gin.Context) {
	list, err := h.addresses.List(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]FunctionEmailAddressResponse, 0, len(list))
	for _, a := range list {
		resp = append(resp, toFunctionEmailAddressResponse(a))
	}
	writeList(c, "function_email_addresses", resp, "")
}

// AddressFunctionResponse is a user function an address can be given to.
type AddressFunctionResponse struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	CanReceiveMessages bool   `json:"can_receive_messages"`
}

// Functions lists the user functions an address can be given to.
func (h *FunctionEmailAddressesHandler) Functions(c *gin.Context) {
	list, err := h.addresses.Functions(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]AddressFunctionResponse, 0, len(list))
	for _, f := range list {
		resp = append(resp, AddressFunctionResponse{ID: f.ID, Name: f.Name, CanReceiveMessages: f.CanReceiveMessages})
	}
	c.JSON(http.StatusOK, gin.H{"functions": resp})
}

// Create adds an address ({function, address}).
func (h *FunctionEmailAddressesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	fn := requiredField[string](d, "function")
	addr := requiredField[string](d, "address")
	if !d.finish(c) {
		return
	}
	a, err := h.addresses.Create(c.Request.Context(), domain.FunctionEmailAddress{FunctionID: fn.Value, Address: addr.Value})
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/function-email-addresses/"+a.ID, toFunctionEmailAddressResponse(a))
}

// Patch changes an address or its function.
func (h *FunctionEmailAddressesHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}
	p := usecase.FunctionEmailAddressPatch{FunctionID: field[string](d, "function"), Address: field[string](d, "address")}
	if !d.finish(c) {
		return
	}
	a, err := h.addresses.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toFunctionEmailAddressResponse(a))
}

// Delete soft-deletes an address.
func (h *FunctionEmailAddressesHandler) Delete(c *gin.Context) {
	if err := h.addresses.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func toFunctionEmailAddressResponse(a domain.FunctionEmailAddress) FunctionEmailAddressResponse {
	return FunctionEmailAddressResponse{
		ID: a.ID, Function: MessageFunctionResponse{ID: a.FunctionID, Name: a.FunctionName}, Address: a.Address,
		MetaResponse: toMetaResponse(a.Meta),
	}
}
