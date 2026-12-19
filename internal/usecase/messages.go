package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
)

// MessageService manages the chat messages of the session's scope. Reading
// needs domain.PermissionMessagesView and is limited to the messages the
// session's function sent or receives, unless the session has
// domain.PermissionMessagesViewAll; writing needs
// domain.PermissionMessagesSend and the chat enabled in the scope.
type MessageService struct {
	repo      MessageRepository
	tags      MessageTagRepository
	settings  MessageSettingsRepository
	scopes    CatalogRepository
	functions UserFunctionRepository
	// blobs stores and serves the attachments.
	blobs BlobStore
}

// MessageDeps are the dependencies of a MessageService.
type MessageDeps struct {
	Messages MessageRepository
	Tags     MessageTagRepository
	Settings MessageSettingsRepository
	// Scopes are the mission scopes the messages are sent in, Functions the
	// user functions sending and receiving them.
	Scopes    CatalogRepository
	Functions UserFunctionRepository
	// Blobs stores and serves the attachments.
	Blobs BlobStore
}

// NewMessageService creates a MessageService.
func NewMessageService(d MessageDeps) *MessageService {
	return &MessageService{
		repo: d.Messages, tags: d.Tags, settings: d.Settings, scopes: d.Scopes, functions: d.Functions, blobs: d.Blobs,
	}
}

// MessageDraft is a message to send: the To and CC functions, the priority
// (1-4), the text, the tags, the transmission way, the origin and the
// attachments (all optional).
type MessageDraft struct {
	To                []string
	CC                []string
	Priority          int
	Text              string
	TagIDs            []string
	TransmissionWayID string
	Origin            string
	Files             []MessageUpload
}

// MessageUpload is a file to attach to a new message. Its extension must be
// one of domain.MessageAttachmentTypes and its content of that type; the
// declared media type is ignored.
type MessageUpload struct {
	// Name is the client's file name; any directory part is dropped.
	Name    string
	Content io.Reader
}

// MessageQuery selects the messages listed: the box (inbox when empty), a
// tag and whether only those the session's function has yet to acknowledge.
type MessageQuery struct {
	Box            domain.MessageBox
	TagID          string
	Unacknowledged bool
	domain.Page
}

// session returns the caller's session after checking that it holds perm.
func messageSession(ctx context.Context, perm string) (domain.Session, error) {
	if err := requirePermission(ctx, perm); err != nil {
		return domain.Session{}, err
	}

	s, ok := domain.SessionFrom(ctx)
	if !ok {
		return domain.Session{}, fmt.Errorf("%w: %w", domain.ErrForbidden, domain.ErrSessionRequired)
	}

	return s, nil
}

// ChatEnabled reports whether the chat is on in the caller's session scope.
func (s *MessageService) ChatEnabled(ctx context.Context) (bool, error) {
	sess, ok := domain.SessionFrom(ctx)
	if !ok {
		return false, nil
	}

	return s.chatEnabled(ctx, sess.ScopeID)
}

func (s *MessageService) chatEnabled(ctx context.Context, scopeID string) (bool, error) {
	if scopeID == "" {
		set, err := s.settings.Get(ctx)
		if err != nil {
			return false, fmt.Errorf("loading message settings: %w", err)
		}

		return set.GlobalChatEnabled, nil
	}

	scope, err := s.scopes.Get(ctx, domain.CatalogScopes, scopeID)
	if err != nil {
		return false, fmt.Errorf("loading scope %q: %w", scopeID, err)
	}

	return scope.ChatEnabled, nil
}

// List returns a page of the messages of the session's scope in q.Box,
// newest first, and the cursor of the next page. The all box needs
// domain.PermissionMessagesViewAll.
func (s *MessageService) List(ctx context.Context, q MessageQuery) ([]domain.Message, string, error) {
	sess, err := messageSession(ctx, domain.PermissionMessagesView)
	if err != nil {
		return nil, "", err
	}

	if q.Box == "" {
		q.Box = domain.MessageInbox
	}

	switch q.Box {
	case domain.MessageInbox, domain.MessageSent:
	case domain.MessageAll:
		if err := requirePermission(ctx, domain.PermissionMessagesViewAll); err != nil {
			return nil, "", err
		}
	default:
		return nil, "", fmt.Errorf("%w: box must be inbox, sent or all", ErrInvalidFilter)
	}

	if err := checkRef("tag", q.TagID); err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrInvalidFilter, err)
	}

	p, want, err := normalizePage(q.Page)
	if err != nil {
		return nil, "", err
	}

	list, err := s.repo.List(ctx, domain.MessageFilter{
		Scope: domain.ScopeFilterFrom(ctx), Box: q.Box, FunctionID: sess.FunctionID,
		TagID: q.TagID, Unacknowledged: q.Unacknowledged, Page: p,
	})
	if err != nil {
		return nil, "", fmt.Errorf("listing messages: %w", err)
	}

	list, next := pageOf(list, want, func(m domain.Message) string { return m.ID })
	list = slicesx.NonNil(list)

	return list, next, nil
}

// Get returns the message id if the caller may read it.
func (s *MessageService) Get(ctx context.Context, id string) (domain.Message, error) {
	sess, err := messageSession(ctx, domain.PermissionMessagesView)
	if err != nil {
		return domain.Message{}, err
	}

	return s.visible(ctx, sess, id)
}

// visible loads the message id, which must be in the session's scope and
// sent or received by its function unless it has
// domain.PermissionMessagesViewAll; else it does not exist.
func (s *MessageService) visible(ctx context.Context, sess domain.Session, id string) (domain.Message, error) {
	if err := requireID(id); err != nil {
		return domain.Message{}, err
	}

	m, err := s.repo.Get(ctx, id)
	if err == nil && (m.ScopeID != sess.ScopeID ||
		(!m.VisibleTo(sess.FunctionID) && !domain.PermissionsFrom(ctx).Has(domain.PermissionMessagesViewAll))) {
		err = fmt.Errorf("%w: message %q", domain.ErrNotFound, id)
	}

	if err != nil {
		return domain.Message{}, fmt.Errorf("loading message %q: %w", id, err)
	}

	return m, nil
}

// Create sends d from the session's function in its scope. Every function
// with AlwaysCC that is neither the sender nor already a receiver is added
// as CC.
func (s *MessageService) Create(ctx context.Context, d MessageDraft) (domain.Message, error) {
	sess, err := s.sendingSession(ctx)
	if err != nil {
		return domain.Message{}, err
	}

	if err := validateMessageDraft(d); err != nil {
		return domain.Message{}, err
	}

	m := domain.Message{
		ScopeID: sess.ScopeID, SenderFunctionID: sess.FunctionID, SenderFunctionName: sess.FunctionName,
		Priority: d.Priority, Text: d.Text, Receivers: []domain.MessageReceiver{},
		TransmissionWayID: strings.ToLower(strings.TrimSpace(d.TransmissionWayID)),
		Origin:            strings.TrimSpace(d.Origin),
	}
	if m.TransmissionWayID != "" && !validID(m.TransmissionWayID) {
		return domain.Message{}, fmt.Errorf("%w: transmission way %q does not exist", domain.ErrInvalidReference, m.TransmissionWayID)
	}

	if m.Receivers, err = s.resolveReceivers(ctx, sess.FunctionID, d); err != nil {
		return domain.Message{}, err
	}

	if m.TagIDs, err = s.checkTags(ctx, d.TagIDs, nil); err != nil {
		return domain.Message{}, err
	}

	if m.Files, err = s.storeUploads(ctx, d.Files); err != nil {
		return domain.Message{}, err
	}

	out, err := s.repo.Create(ctx, m)
	if err != nil {
		return domain.Message{}, fmt.Errorf("creating message: %w", err)
	}

	return out, nil
}

// sendingSession returns the session of a caller that may send messages in
// a scope whose chat is on.
func (s *MessageService) sendingSession(ctx context.Context) (domain.Session, error) {
	sess, err := messageSession(ctx, domain.PermissionMessagesSend)
	if err != nil {
		return domain.Session{}, err
	}

	on, err := s.chatEnabled(ctx, sess.ScopeID)
	if err != nil {
		return domain.Session{}, err
	}

	if !on {
		return domain.Session{}, domain.ErrChatDisabled
	}

	return sess, nil
}

// resolveReceivers returns the receivers of d sent by the function sender:
// its To, its CC, then every AlwaysCC function not addressed yet.
func (s *MessageService) resolveReceivers(ctx context.Context, sender string, d MessageDraft) ([]domain.MessageReceiver, error) {
	fns, err := s.functions.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading user functions: %w", err)
	}

	r := receivers{byID: make(map[string]domain.UserFunction, len(fns)), list: []domain.MessageReceiver{}}
	for _, f := range fns {
		r.byID[f.ID] = f
	}

	for _, id := range d.To {
		if err := r.add(id, domain.MessageTo); err != nil {
			return nil, err
		}
	}

	for _, id := range d.CC {
		if err := r.add(id, domain.MessageCC); err != nil {
			return nil, err
		}
	}

	for _, f := range fns {
		if f.AlwaysCC && f.CanReceiveMessages && f.ID != sender && !r.has(f.ID) {
			r.list = append(r.list, domain.MessageReceiver{FunctionID: f.ID, FunctionName: f.Name, Kind: domain.MessageCC})
		}
	}

	return r.list, nil
}

// receivers collects the receivers of a message from the user functions.
type receivers struct {
	byID map[string]domain.UserFunction
	list []domain.MessageReceiver
}

func (r *receivers) has(id string) bool {
	return slices.ContainsFunc(r.list, func(x domain.MessageReceiver) bool { return x.FunctionID == id })
}

// add addresses the user function id as kind. It must exist, receive
// messages and not be addressed yet.
func (r *receivers) add(id string, kind domain.MessageReceiverKind) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == domain.AllPermissionsFunctionID {
		return fmt.Errorf("%w: the %s function cannot receive messages", domain.ErrInvalid, domain.AllPermissionsFunctionName)
	}

	f, ok := r.byID[id]
	switch {
	case !validID(id) || !ok:
		return fmt.Errorf("%w: user function %q does not exist", domain.ErrInvalidReference, id)
	case !f.CanReceiveMessages:
		return fmt.Errorf("%w: user function %q cannot receive messages", domain.ErrInvalid, f.Name)
	case r.has(id):
		return fmt.Errorf("%w: user function %q is addressed twice", domain.ErrInvalid, f.Name)
	}

	r.list = append(r.list, domain.MessageReceiver{FunctionID: id, FunctionName: f.Name, Kind: kind})

	return nil
}

// storeUploads puts the attachments into the blob store, each content
// checked against its extension's type, so a renamed file is refused and
// nothing is served under a type other than its own. As with log files, a
// message that then fails leaves at most unreferenced blobs behind.
func (s *MessageService) storeUploads(ctx context.Context, uploads []MessageUpload) ([]domain.MessageFile, error) {
	if len(uploads) == 0 {
		return []domain.MessageFile{}, nil
	}

	if s.blobs == nil {
		return nil, errors.New("storing attachments: no blob store")
	}

	files := make([]domain.MessageFile, 0, len(uploads))
	for _, u := range uploads {
		name := baseName(u.Name)
		want, _ := messageAttachmentType(name)

		content, got, err := detectMediaType(u.Content, "")
		if err != nil {
			return nil, fmt.Errorf("reading file %q: %w", name, err)
		}

		if got != want {
			return nil, fmt.Errorf("%w: the content of %q is not %s", domain.ErrInvalid, name, want)
		}

		digest, size, err := s.blobs.Put(ctx, content)
		if err != nil {
			return nil, fmt.Errorf("storing file %q: %w", name, err)
		}

		files = append(files, domain.MessageFile{Filename: name, ContentType: want, Digest: digest, Size: size})
	}

	return files, nil
}

// messageAttachmentType returns the media type of an attachment named name,
// false for an extension that is not allowed.
func messageAttachmentType(name string) (string, bool) {
	t, ok := domain.MessageAttachmentTypes[strings.ToLower(path.Ext(name))]
	return t, ok
}

// OpenFile returns the attachment fileID of the message id, which the
// caller must be able to read. The caller must close it.
func (s *MessageService) OpenFile(ctx context.Context, id, fileID string) (domain.MessageFile, io.ReadSeekCloser, error) {
	m, err := s.Get(ctx, id)
	if err != nil {
		return domain.MessageFile{}, nil, err
	}

	f, ok := m.File(strings.ToLower(fileID))
	if !ok || s.blobs == nil {
		return domain.MessageFile{}, nil, fmt.Errorf("%w: file %q of message %q", domain.ErrNotFound, fileID, id)
	}

	content, err := s.blobs.Open(ctx, f.Digest)
	if err != nil {
		return domain.MessageFile{}, nil, fmt.Errorf("opening file %q of message %q: %w", fileID, id, err)
	}

	return f, content, nil
}

// UpdateTags replaces the tags of the message id, which the caller must be
// able to read.
func (s *MessageService) UpdateTags(ctx context.Context, id string, tagIDs []string) (domain.Message, error) {
	sess, err := messageSession(ctx, domain.PermissionMessagesView)
	if err != nil {
		return domain.Message{}, err
	}

	if _, err := s.visible(ctx, sess, id); err != nil {
		return domain.Message{}, err
	}

	out, err := s.repo.UpdateTags(ctx, id, func(m *domain.Message) error {
		ids, err := s.checkTags(ctx, tagIDs, m.TagIDs)
		if err != nil {
			return err
		}

		m.TagIDs = ids

		return nil
	})
	if err != nil {
		return domain.Message{}, fmt.Errorf("updating the tags of message %q: %w", id, err)
	}

	return out, nil
}

// checkTags deduplicates ids, keeping the order. Each must be an active
// global tag or one of the session's scope, or one of kept (the tags the
// message has already, which may have been deleted since).
func (s *MessageService) checkTags(ctx context.Context, ids, kept []string) ([]string, error) {
	out := []string{}

	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if !validID(id) {
			return nil, fmt.Errorf("%w: tag %q is not a UUID", domain.ErrInvalid, id)
		}

		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}

	if len(out) > domain.MaxMessageTags {
		return nil, fmt.Errorf("%w: a message has at most %d tags", domain.ErrInvalid, domain.MaxMessageTags)
	}

	var active []domain.MessageTag

	for _, id := range out {
		if slices.Contains(kept, id) {
			continue
		}

		if active == nil {
			var err error
			if active, err = s.tags.List(ctx, domain.ScopeFilterFrom(ctx), false); err != nil {
				return nil, fmt.Errorf("loading message tags: %w", err)
			}
		}

		if !slices.ContainsFunc(active, func(t domain.MessageTag) bool { return t.ID == id }) {
			return nil, fmt.Errorf("%w: tag %q does not exist in this scope", domain.ErrInvalidReference, id)
		}
	}

	return out, nil
}

// Acknowledge acknowledges the message id for the session's function, which
// must be one of its To receivers (else domain.ErrForbidden). A second
// acknowledgement is domain.ErrConflict.
func (s *MessageService) Acknowledge(ctx context.Context, id string) (domain.Message, error) {
	sess, err := messageSession(ctx, domain.PermissionMessagesView)
	if err != nil {
		return domain.Message{}, err
	}

	m, err := s.visible(ctx, sess, id)
	if err != nil {
		return domain.Message{}, err
	}

	if rc, ok := m.Receiver(sess.FunctionID); !ok || rc.Kind != domain.MessageTo {
		return domain.Message{}, fmt.Errorf("%w: only a To receiver acknowledges a message", domain.ErrForbidden)
	}

	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return domain.Message{}, domain.ErrNoActor
	}

	out, err := s.repo.Acknowledge(ctx, id, sess.FunctionID, actor)
	if err != nil {
		return domain.Message{}, fmt.Errorf("acknowledging message %q: %w", id, err)
	}

	return out, nil
}

// Receivers lists the functions that can be addressed, ordered by name.
func (s *MessageService) Receivers(ctx context.Context) ([]domain.MessageReceiverOption, error) {
	if _, err := messageSession(ctx, domain.PermissionMessagesView); err != nil {
		return nil, err
	}

	fns, err := s.functions.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading user functions: %w", err)
	}

	out := []domain.MessageReceiverOption{}

	for _, f := range fns {
		if f.CanReceiveMessages {
			out = append(out, domain.MessageReceiverOption{ID: f.ID, Name: f.Name, AlwaysCC: f.AlwaysCC})
		}
	}

	return out, nil
}

func validateMessageDraft(d MessageDraft) error {
	if d.Priority < domain.MessagePriorityHighest || d.Priority > domain.MessagePriorityLowest {
		return fmt.Errorf("%w: priority must be between %d and %d", domain.ErrInvalid, domain.MessagePriorityHighest, domain.MessagePriorityLowest)
	}

	if err := checkNotBlank("text", d.Text); err != nil {
		return err
	}

	if err := checkMaxLen("text", d.Text, domain.MaxMessageTextLength); err != nil {
		return err
	}

	if err := checkMaxLen("origin", strings.TrimSpace(d.Origin), domain.MaxMessageOriginLength); err != nil {
		return err
	}

	if len(d.To) == 0 {
		return fmt.Errorf("%w: address at least one To function", domain.ErrInvalid)
	}

	if len(d.To)+len(d.CC) > domain.MaxMessageReceivers {
		return fmt.Errorf("%w: a message has at most %d receivers", domain.ErrInvalid, domain.MaxMessageReceivers)
	}

	if len(d.Files) > domain.MaxMessageFiles {
		return fmt.Errorf("%w: a message has at most %d files", domain.ErrInvalid, domain.MaxMessageFiles)
	}

	for _, f := range d.Files {
		name := baseName(f.Name)
		if err := checkNotBlank("file name", name); err != nil {
			return err
		}

		if err := checkMaxLen("file name", name, maxMessageFilenameLength); err != nil {
			return err
		}

		if _, ok := messageAttachmentType(name); !ok {
			return fmt.Errorf("%w: %q: only %s files can be attached", domain.ErrInvalid, name, attachmentExtensions())
		}
	}

	return nil
}

// maxMessageFilenameLength is message_files.filename's limit.
const maxMessageFilenameLength = 255

// attachmentExtensions lists the allowed extensions, sorted: ".gif, .jpeg, …".
func attachmentExtensions() string {
	exts := slices.Sorted(maps.Keys(domain.MessageAttachmentTypes))
	return strings.Join(exts, ", ")
}

// MessageTagService manages the message tags. Global tags are changed by
// admins only; a scope's tags by its sessions with
// domain.PermissionMessagesView.
type MessageTagService struct {
	repo MessageTagRepository
}

// NewMessageTagService creates a MessageTagService.
func NewMessageTagService(repo MessageTagRepository) *MessageTagService {
	return &MessageTagService{repo: repo}
}

// MessageTagPatch is a change of a tag's name and color.
type MessageTagPatch struct {
	Name  Field[string]
	Color Field[string]
}

var tagColorRE = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// tagAccess checks that the caller may read the tags: with
// domain.PermissionMessagesView, or as an admin.
func tagAccess(ctx context.Context) error {
	if domain.CallerFrom(ctx).Admin {
		return nil
	}

	return requirePermission(ctx, domain.PermissionMessagesView)
}

// List returns the global tags and those of the session's scope, global
// first, each by name.
func (s *MessageTagService) List(ctx context.Context) ([]domain.MessageTag, error) {
	return s.list(ctx, false)
}

// ListIncludingDeleted is List with the deleted tags too, so messages can
// show them.
func (s *MessageTagService) ListIncludingDeleted(ctx context.Context) ([]domain.MessageTag, error) {
	return s.list(ctx, true)
}

func (s *MessageTagService) list(ctx context.Context, includeDeleted bool) ([]domain.MessageTag, error) {
	if err := tagAccess(ctx); err != nil {
		return nil, err
	}

	scope := domain.ScopeFilterFrom(ctx)
	if scope == "" {
		return []domain.MessageTag{}, nil
	}

	list, err := s.repo.List(ctx, scope, includeDeleted)
	if err != nil {
		return nil, fmt.Errorf("listing message tags: %w", err)
	}

	list = slicesx.NonNil(list)

	return list, nil
}

// Create adds a global tag (admins only) or one of the session's scope.
func (s *MessageTagService) Create(ctx context.Context, t domain.MessageTag) (domain.MessageTag, error) {
	t = domain.MessageTag{Name: strings.TrimSpace(t.Name), Color: strings.ToLower(strings.TrimSpace(t.Color)), Global: t.Global}
	if t.Global {
		if !domain.CallerFrom(ctx).Admin {
			return domain.MessageTag{}, fmt.Errorf("%w: only admins create global tags", domain.ErrForbidden)
		}
	} else {
		if err := requirePermission(ctx, domain.PermissionMessagesView); err != nil {
			return domain.MessageTag{}, err
		}

		sess, ok := domain.SessionFrom(ctx)
		if !ok {
			return domain.MessageTag{}, fmt.Errorf("%w: %w", domain.ErrForbidden, domain.ErrSessionRequired)
		}

		t.ScopeID = sess.ScopeID
	}

	if err := validateMessageTag(t); err != nil {
		return domain.MessageTag{}, err
	}

	out, err := s.repo.Create(ctx, t)
	if err != nil {
		return domain.MessageTag{}, fmt.Errorf("creating message tag: %w", err)
	}

	return out, nil
}

// changeable checks that the caller may change t: a global tag as an admin,
// a scope tag of its session's scope with domain.PermissionMessagesView or
// as an admin. Others' scope tags do not exist for it.
func changeable(ctx context.Context, t domain.MessageTag) error {
	if t.Global {
		if !domain.CallerFrom(ctx).Admin {
			return fmt.Errorf("%w: only admins change global tags", domain.ErrForbidden)
		}

		return nil
	}

	// Tags belong to one scope's chat: not to the scopes above it.
	if !domain.InOwnScope(ctx, t.ScopeID) {
		return fmt.Errorf("%w: message tag %q", domain.ErrNotFound, t.ID)
	}

	return tagAccess(ctx)
}

// Update renames or recolors the tag id.
func (s *MessageTagService) Update(ctx context.Context, id string, p MessageTagPatch) (domain.MessageTag, error) {
	if err := tagAccess(ctx); err != nil {
		return domain.MessageTag{}, err
	}

	if err := requireID(id); err != nil {
		return domain.MessageTag{}, err
	}

	out, err := s.repo.Update(ctx, id, func(t *domain.MessageTag) error {
		if err := changeable(ctx, *t); err != nil {
			return err
		}

		p.Name.apply(&t.Name)
		p.Color.apply(&t.Color)
		t.Name, t.Color = strings.TrimSpace(t.Name), strings.ToLower(strings.TrimSpace(t.Color))

		return validateMessageTag(*t)
	})
	if err != nil {
		return domain.MessageTag{}, fmt.Errorf("updating message tag %q: %w", id, err)
	}

	return out, nil
}

// Delete soft-deletes the tag id; messages keep showing it.
func (s *MessageTagService) Delete(ctx context.Context, id string) error {
	if err := tagAccess(ctx); err != nil {
		return err
	}

	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id, func(t domain.MessageTag) error { return changeable(ctx, t) }); err != nil {
		return fmt.Errorf("deleting message tag %q: %w", id, err)
	}

	return nil
}

func validateMessageTag(t domain.MessageTag) error {
	if err := checkNotBlank("name", t.Name); err != nil {
		return err
	}

	if err := checkMaxLen("name", t.Name, domain.MaxMessageTagNameLength); err != nil {
		return err
	}

	if !tagColorRE.MatchString(t.Color) {
		return fmt.Errorf("%w: color must be #rrggbb", domain.ErrInvalid)
	}

	return nil
}

// MessageSettingsService manages the message settings: readable by every
// caller, changed by admins (checked by the router).
type MessageSettingsService struct {
	repo MessageSettingsRepository
}

// NewMessageSettingsService creates a MessageSettingsService.
func NewMessageSettingsService(repo MessageSettingsRepository) *MessageSettingsService {
	return &MessageSettingsService{repo: repo}
}

// MessageSettingsPatch is a change of the message settings.
type MessageSettingsPatch struct {
	PriorityLabels    Field[[]string]
	GlobalChatEnabled Field[bool]
}

// Get returns the message settings.
func (s *MessageSettingsService) Get(ctx context.Context) (domain.MessageSettings, error) {
	m, err := s.repo.Get(ctx)
	if err != nil {
		return domain.MessageSettings{}, fmt.Errorf("loading message settings: %w", err)
	}

	return m, nil
}

// Update changes the message settings. The four priority labels are
// trimmed and must not be blank.
func (s *MessageSettingsService) Update(ctx context.Context, p MessageSettingsPatch) (domain.MessageSettings, error) {
	var labels []string

	if p.PriorityLabels.Set {
		if len(p.PriorityLabels.Value) != domain.MessagePriorityLowest {
			return domain.MessageSettings{}, fmt.Errorf("%w: priority_labels must list %d labels", domain.ErrInvalid, domain.MessagePriorityLowest)
		}

		for i, l := range p.PriorityLabels.Value {
			l = strings.TrimSpace(l)

			field := fmt.Sprintf("priority_labels[%d]", i)
			if err := checkNotBlank(field, l); err != nil {
				return domain.MessageSettings{}, err
			}

			if err := checkMaxLen(field, l, domain.MaxMessagePriorityLabelLength); err != nil {
				return domain.MessageSettings{}, err
			}

			labels = append(labels, l)
		}
	}

	m, err := s.repo.Update(ctx, func(m *domain.MessageSettings) error {
		if labels != nil {
			m.PriorityLabels = labels
		}

		p.GlobalChatEnabled.apply(&m.GlobalChatEnabled)

		return nil
	})
	if err != nil {
		return domain.MessageSettings{}, fmt.Errorf("updating message settings: %w", err)
	}

	return m, nil
}
