package domain_test

import (
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
)

func TestReportViewerCanSee(t *testing.T) {
	t.Parallel()

	unsigned := domain.Report{CreatedBy: userAlice}
	signed := domain.Report{CreatedBy: userAlice, Signed: &domain.ReportSigning{
		Signatures: []domain.Signature{{UserID: userIDBob}, {Name: "External"}},
	}}
	shared := domain.Report{CreatedBy: userAlice, SharedUsers: []string{userIDBob}, SharedGroups: []string{"ops"}}

	tests := []struct {
		name string
		v    domain.ReportViewer
		r    domain.Report
		want bool
	}{
		{"admin", domain.ReportViewer{IsAdmin: true}, unsigned, true},
		{"creator", domain.ReportViewer{Username: userAlice}, unsigned, true},
		{"other", domain.ReportViewer{Username: userBob, UserID: userIDBob}, unsigned, false},
		{"user signer", domain.ReportViewer{Username: userBob, UserID: userIDBob}, signed, true},
		{"signer without user", domain.ReportViewer{Username: userBob}, signed, false},
		{"unknown", domain.ReportViewer{}, domain.Report{}, false},
		{"shared user", domain.ReportViewer{Username: userBob, UserID: userIDBob}, shared, true},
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
			ID: "m1", OccurredEvent: eventFire, Status: domain.MissionDone, TypeID: "t1", TypeGroupID: "g1",
			Address: domain.Address{Street: "Main St", HouseNumber: "1", City: "Bonn", Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1}},
			Meta:    domain.Meta{CreatedBy: userAlice, CreatedAt: at},
		},
		Entries: []domain.LogEntry{
			{ID: "e1", Text: "Arrived", CreatedAt: at},
			{ID: "e2", Text: "Wrong", TypeID: "lt", Revoked: &domain.Revocation{At: at, Reason: "typo", By: userAlice}},
		},
		Files:     map[string][]domain.LogFile{"e1": {{ID: "f1", EntryID: "e1", Name: "a.png", MediaType: "image/png", TypeID: "deleted"}}},
		Images:    map[string]string{"f1": "data:image/png;base64,AA=="},
		TypeNames: map[string]string{"t1": "Building", "g1": eventFire, "lt": "Radio"},
		UserNames: map[string]string{userAlice: "Alice A."},
		Location:  berlin,
	}

	ctx := r.Context()

	m := testutil.As[map[string]any](t, ctx["mission"])
	if m["status_label"] != "Done" || testutil.As[map[string]any](t, m["type"])["name"] != "Building" ||
		testutil.As[map[string]any](t, m["type_group"])["name"] != eventFire || m["created_by"] != "Alice A." ||
		testutil.As[map[string]any](t, m["address"])["text"] != "Main St 1, Bonn" || testutil.As[map[string]any](t, m["address"])["latitude"] != 50.7 {
		t.Errorf("mission %v", m)
	}

	if got := testutil.As[time.Time](t, m["created_at"]); got.Location() != berlin || got.Hour() != 11 {
		t.Errorf("created_at %v, want 11:00 in Berlin", got)
	}

	entries := testutil.As[[]map[string]any](t, ctx["entries"])
	if entries[0]["number"] != 1 || entries[0]["type"] != nil || entries[0]["revoked"] != false ||
		entries[1]["revoked"] != true || entries[1]["revoke_reason"] != "typo" || entries[1]["revoked_by"] != "Alice A." ||
		testutil.As[map[string]any](t, entries[1]["type"])["name"] != "Radio" {
		t.Errorf("entries %v", entries)
	}

	files := testutil.As[[]map[string]any](t, ctx["files"])
	if len(files) != 1 || files[0]["is_image"] != true || files[0]["data_uri"] == "" ||
		testutil.As[map[string]any](t, files[0]["type"])["name"] != "deleted" {
		t.Errorf("files %v", files)
	}

	if uri := testutil.As[[]map[string]any](t, r.DataContext()["files"])[0]["data_uri"]; uri != "" {
		t.Errorf("DataContext data_uri = %q, want empty", uri)
	}
}
