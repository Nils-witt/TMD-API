package domain_test

import (
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func TestReportViewerCanSee(t *testing.T) {
	t.Parallel()
	unsigned := domain.Report{Meta: domain.Meta{CreatedBy: "alice"}}
	signed := domain.Report{Meta: domain.Meta{CreatedBy: "alice"}, Signed: &domain.ReportSigning{
		Signatures: []domain.Signature{{UserID: "u-bob"}, {Name: "External"}},
	}}
	shared := domain.Report{Meta: domain.Meta{CreatedBy: "alice"}, SharedUsers: []string{"u-bob"}, SharedGroups: []string{"ops"}}
	tests := []struct {
		name string
		v    domain.ReportViewer
		r    domain.Report
		want bool
	}{
		{"admin", domain.ReportViewer{IsAdmin: true}, unsigned, true},
		{"creator", domain.ReportViewer{Username: "alice"}, unsigned, true},
		{"other", domain.ReportViewer{Username: "bob", UserID: "u-bob"}, unsigned, false},
		{"user signer", domain.ReportViewer{Username: "bob", UserID: "u-bob"}, signed, true},
		{"signer without user", domain.ReportViewer{Username: "bob"}, signed, false},
		{"unknown", domain.ReportViewer{}, domain.Report{}, false},
		{"shared user", domain.ReportViewer{Username: "bob", UserID: "u-bob"}, shared, true},
		{"shared group", domain.ReportViewer{Username: "carol", Groups: []string{"x", "ops"}}, shared, true},
		{"other group", domain.ReportViewer{Username: "carol", UserID: "u-carol", Groups: []string{"x"}}, shared, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.v.CanSee(tt.r); got != tt.want {
				t.Errorf("CanSee = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestMissionReportContext(t *testing.T) {
	t.Parallel()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	r := domain.MissionReport{
		Mission: domain.Mission{
			ID: "m1", OccurredEvent: "Fire", Status: domain.MissionDone, TypeID: "t1", TypeGroupID: "g1",
			Address: domain.Address{Street: "Main St", HouseNumber: "1", City: "Bonn", Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1}},
			Meta:    domain.Meta{CreatedBy: "alice", CreatedAt: at},
		},
		Entries: []domain.LogEntry{
			{ID: "e1", Text: "Arrived", Meta: domain.Meta{CreatedAt: at}},
			{ID: "e2", Text: "Wrong", TypeID: "lt", Revoked: &domain.Revocation{At: at, Reason: "typo", By: "alice"}},
		},
		Files:     map[string][]domain.LogFile{"e1": {{ID: "f1", EntryID: "e1", Name: "a.png", MediaType: "image/png", TypeID: "deleted"}}},
		Images:    map[string]string{"f1": "data:image/png;base64,AA=="},
		TypeNames: map[string]string{"t1": "Building", "g1": "Fire", "lt": "Radio"},
		UserNames: map[string]string{"alice": "Alice A."},
		Location:  berlin,
	}

	ctx := r.Context()
	m := ctx["mission"].(map[string]any)
	if m["status_label"] != "Done" || m["type"].(map[string]any)["name"] != "Building" ||
		m["type_group"].(map[string]any)["name"] != "Fire" || m["created_by"] != "Alice A." ||
		m["address"].(map[string]any)["text"] != "Main St 1, Bonn" || m["address"].(map[string]any)["latitude"] != 50.7 {
		t.Errorf("mission %v", m)
	}
	if got := m["created_at"].(time.Time); got.Location() != berlin || got.Hour() != 11 {
		t.Errorf("created_at %v, want 11:00 in Berlin", got)
	}
	entries := ctx["entries"].([]map[string]any)
	if entries[0]["number"] != 1 || entries[0]["type"] != nil || entries[0]["revoked"] != false ||
		entries[1]["revoked"] != true || entries[1]["revoke_reason"] != "typo" || entries[1]["revoked_by"] != "Alice A." ||
		entries[1]["type"].(map[string]any)["name"] != "Radio" {
		t.Errorf("entries %v", entries)
	}
	files := ctx["files"].([]map[string]any)
	if len(files) != 1 || files[0]["is_image"] != true || files[0]["data_uri"] == "" ||
		files[0]["type"].(map[string]any)["name"] != "deleted" {
		t.Errorf("files %v", files)
	}
	if uri := r.DataContext()["files"].([]map[string]any)[0]["data_uri"]; uri != "" {
		t.Errorf("DataContext data_uri = %q, want empty", uri)
	}
}
