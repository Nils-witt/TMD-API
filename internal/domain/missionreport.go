package domain

import (
	"slices"
	"strings"
	"time"
)

// MissionReport holds what an export template renders a mission from. Context
// turns it into the template variables (see Context for their names). Revoked
// entries and files are included and flagged, so a template decides how to
// show them.
type MissionReport struct {
	Mission Mission
	// Entries is the mission's logbook, oldest first, revoked entries
	// included.
	Entries []LogEntry
	// Files are the files of the entries, by entry ID, oldest first, revoked
	// ones included.
	Files map[string][]LogFile
	// Images are the data URIs of the active image files, by file ID.
	Images map[string]string
	// Tasks are the mission's tasks that are not archived, in the order they
	// are shown.
	Tasks []Task
	// TypeNames are the names of the mission types, mission type groups,
	// logbook types and file types, by ID.
	TypeNames map[string]string
	// UserNames are the display names of the users, by normalised username;
	// a username without one is shown as is.
	UserNames map[string]string
	// ExportedAt and ExportedBy (a username) are when and by whom the report
	// is made.
	ExportedAt time.Time
	ExportedBy string
	// Intermediate is set for an intermediate report: a PDF of a mission in
	// any status that is not stored as a Report.
	Intermediate bool
	// Location is the time zone the times are shown in; nil is UTC.
	Location *time.Location
}

// Template variable names used by several parts of a report.
const (
	reportKeyID        = "id"
	reportKeyType      = "type"
	reportKeyText      = "text"
	reportKeyName      = "name"
	reportKeyCreatedBy = "created_by"
	reportKeyCreatedAt = "created_at"
	reportKeyRevoked   = "revoked"
	reportKeyRevokedAt = "revoked_at"
	reportKeyRevokedBy = "revoked_by"
	reportKeyReason    = "revoke_reason"
)

// missionStatusLabels are how the mission statuses are shown.
var missionStatusLabels = map[MissionStatus]string{
	MissionDraft: "Draft", MissionOpen: "Open", MissionInProgress: "In progress",
	MissionDone: "Done", MissionClosed: "Closed",
}

// Context returns the template variables of the report:
//
//   - mission: id, event, status, status_label, tags, type and type_group
//     (id, name; nil for none), scope (id, name; nil for the Global scope),
//     address (street, house_number, city,
//     district, object_name, latitude, longitude, text), callee,
//     callee_phone, created_by, created_at, updated_by, updated_at;
//   - entries, oldest first: id, number (its position in the logbook,
//     revoked entries included), created_at, type (id, name; nil for a
//     free-text type), text, created_by, sender, receiver, revoked,
//     revoked_at, revoke_reason, revoked_by, files;
//   - files, the files of every entry: id, entry_id, name, type (id, name),
//     media_type, size, content_text, created_by, created_at, revoked,
//     revoked_at, revoke_reason, revoked_by, is_image, data_uri (empty
//     unless an active image);
//   - tasks, those not archived, scheduled ones first by time: id, name,
//     description, scheduled_at, done, done_at, done_by, created_by,
//     created_at;
//   - exported_at and exported_by;
//   - is_intermediate, true for an intermediate report, so a template can
//     leave out what only belongs in a final one.
//
// Times are time.Time values in r.Location, or nil when unset; users are
// shown by their display name.
func (r MissionReport) Context() map[string]any {
	files := []map[string]any{}
	entries := make([]map[string]any, 0, len(r.Entries))
	for i, e := range r.Entries {
		entryFiles := make([]map[string]any, 0, len(r.Files[e.ID]))
		for _, f := range r.Files[e.ID] {
			entryFiles = append(entryFiles, r.file(f))
		}
		files = append(files, entryFiles...)
		entries = append(entries, r.entry(e, i+1, entryFiles))
	}

	return map[string]any{
		"mission":         r.mission(),
		"entries":         entries,
		"files":           files,
		"tasks":           r.tasks(),
		"exported_at":     r.time(r.ExportedAt),
		"exported_by":     r.user(r.ExportedBy),
		"is_intermediate": r.Intermediate,
	}
}

// DataContext returns the template variables as Context does, but without the
// content of images: every data_uri is empty. It is what a stored Report
// records of the data it was rendered from.
func (r MissionReport) DataContext() map[string]any {
	r.Images = nil
	return r.Context()
}

func (r MissionReport) mission() map[string]any {
	m := r.Mission
	return map[string]any{
		reportKeyID:        m.ID,
		"event":            m.OccurredEvent,
		"status":           string(m.Status),
		"status_label":     statusLabel(m.Status),
		"tags":             slices.Clone(m.Tags),
		reportKeyType:      r.typeRef(m.TypeID),
		"type_group":       r.typeRef(m.TypeGroupID),
		"scope":            r.typeRef(m.ScopeID),
		"address":          address(m.Address),
		"destination":      address(m.Destination),
		"callee":           m.Callee,
		"callee_phone":     m.CalleePhone,
		reportKeyCreatedBy: r.user(m.CreatedBy),
		reportKeyCreatedAt: r.time(m.CreatedAt),
		"updated_by":       r.user(m.UpdatedBy),
		"updated_at":       r.time(m.UpdatedAt),
	}
}

func address(a Address) map[string]any {
	street := strings.TrimSpace(a.Street + " " + a.HouseNumber)
	var parts []string
	for _, p := range []string{a.ObjectName, street, a.District, a.City} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	out := map[string]any{
		"street": a.Street, "house_number": a.HouseNumber, "city": a.City, "district": a.District,
		"object_name": a.ObjectName, "latitude": nil, "longitude": nil, reportKeyText: strings.Join(parts, ", "),
	}
	if a.Coordinates != nil {
		out["latitude"], out["longitude"] = a.Coordinates.Lat, a.Coordinates.Lon
	}
	return out
}

func (r MissionReport) entry(e LogEntry, number int, files []map[string]any) map[string]any {
	out := map[string]any{
		reportKeyID:        e.ID,
		"number":           number,
		reportKeyCreatedAt: r.time(e.CreatedAt),
		reportKeyType:      r.typeRef(e.TypeID),
		reportKeyText:      e.Text,
		reportKeyCreatedBy: r.user(e.CreatedBy),
		"sender":           e.Sender,
		"receiver":         e.Receiver,
		"files":            files,
	}
	r.revocation(out, e.Revoked)
	return out
}

func (r MissionReport) file(f LogFile) map[string]any {
	out := map[string]any{
		reportKeyID:        f.ID,
		"entry_id":         f.EntryID,
		reportKeyName:      f.Name,
		reportKeyType:      r.typeRef(f.TypeID),
		"media_type":       f.MediaType,
		"size":             f.Size,
		"content_text":     f.ContentText,
		reportKeyCreatedBy: r.user(f.CreatedBy),
		reportKeyCreatedAt: r.time(f.CreatedAt),
		"is_image":         strings.HasPrefix(f.MediaType, "image/"),
		"data_uri":         r.Images[f.ID],
	}
	r.revocation(out, f.Revoked)
	return out
}

// revocation sets the revocation variables of an entry or a file.
func (r MissionReport) revocation(out map[string]any, rev *Revocation) {
	out[reportKeyRevoked] = rev != nil
	out[reportKeyRevokedAt], out[reportKeyReason], out[reportKeyRevokedBy] = nil, "", ""
	if rev != nil {
		out[reportKeyRevokedAt], out[reportKeyReason], out[reportKeyRevokedBy] = r.time(rev.At), rev.Reason, r.user(rev.By)
	}
}

func (r MissionReport) tasks() []map[string]any {
	out := make([]map[string]any, 0, len(r.Tasks))
	for _, t := range r.Tasks {
		out = append(out, map[string]any{
			reportKeyID: t.ID, reportKeyName: t.Name, "description": t.Description,
			"scheduled_at": r.timePtr(t.ScheduledAt), "done": t.DoneAt != nil, "done_at": r.timePtr(t.DoneAt),
			"done_by": r.user(t.DoneBy), reportKeyCreatedBy: r.user(t.CreatedBy), reportKeyCreatedAt: r.time(t.CreatedAt),
		})
	}
	return out
}

// typeRef returns the ID and name of a catalog entry, nil for an empty ID. An
// unknown (e.g. deleted) entry is named by its ID.
func (r MissionReport) typeRef(id string) any {
	if id == "" {
		return nil
	}
	name, ok := r.TypeNames[id]
	if !ok || name == "" {
		name = id
	}
	return map[string]any{reportKeyID: id, reportKeyName: name}
}

func (r MissionReport) user(username string) string {
	if n := r.UserNames[username]; n != "" {
		return n
	}
	return username
}

func (r MissionReport) time(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	loc := r.Location
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc)
}

func (r MissionReport) timePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return r.time(*t)
}

func statusLabel(s MissionStatus) string {
	if l, ok := missionStatusLabels[s]; ok {
		return l
	}
	return string(s)
}
