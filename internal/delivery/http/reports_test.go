package http_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
)

// multipartSigning builds a signed report upload.
func multipartSigning(t *testing.T, signing, pdf string) (string, *bytes.Buffer) {
	t.Helper()

	var buf bytes.Buffer

	w := multipart.NewWriter(&buf)
	if err := w.WriteField("signing", signing); err != nil {
		t.Fatal(err)
	}

	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="signed.pdf"`)
	h.Set("Content-Type", "application/pdf")

	part, err := w.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = part.Write([]byte(pdf))

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	return w.FormDataContentType(), &buf
}

func TestExportTemplateEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// The migration seeds the default template; every caller reads it.
	seeded := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/export-templates", "", 200)["export_templates"])
	if len(seeded) != 1 || testutil.As[map[string]any](t, seeded[0])[fieldName] != "Mission report" {
		t.Fatalf("seeded templates %v", seeded)
	}

	defaultID := testutil.As[string](t, testutil.As[map[string]any](t, seeded[0])["id"])

	const body = `{"name":"Short","source":"<h1>{{ mission.event }}</h1>{% for e in entries %}<p>{{ e.number }} {{ e.text }}</p>{% endfor %}"}`
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/export-templates", body, 403), "needs permission")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"x","source":"{% if %}"}`, 400), "template")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"x","source":"{% include \"a.html\" %}"}`, 400), "template")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"source":""}`, 400), "name is required")
	tpl := e.json(true, http.MethodPost, "/api/v1/export-templates", body, 201)

	id := testutil.As[string](t, tpl["id"])
	if tpl["created_by"] != userJDoe {
		t.Errorf("created %v", tpl)
	}

	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire <b>3rd</b> floor"}`, 201)["id"])
	e.json(false, http.MethodPost, "/api/v1/log-entries", `{"mission":"`+mission+`","text":"Arrived"}`, 201)
	revoked := e.json(false, http.MethodPost, "/api/v1/log-entries", `{"mission":"`+mission+`","text":"Wrong"}`, 201)
	e.json(false, http.MethodPost, "/api/v1/log-entries/"+testutil.As[string](t, testutil.As[map[string]any](t, revoked["entry"])["id"])+"/revoke", `{"reason":"typo"}`, 200)

	// Preview is for the admin group; output is escaped.
	e.json(false, http.MethodPost, "/api/v1/export-templates/preview", `{"mission":"`+mission+`","source":""}`, 403)

	page := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/export-templates/preview", `{"mission":"`+mission+`","source":"{{ mission.event }}|{{ entries|length }}"}`, 200)["html"])
	if !strings.Contains(page, "Fire &lt;b&gt;3rd&lt;/b&gt; floor|2") || !strings.Contains(page, "Content-Security-Policy") {
		t.Errorf("preview %s", page)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates/preview", `{"mission":"`+missingID+`","source":""}`, 422), "mission")

	// The preview of an intermediate report carries the flag and the watermark.
	page = testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/export-templates/preview",
		`{"mission":"`+mission+`","source":"{% if is_intermediate %}draft{% endif %}","is_intermediate":true}`, 200)["html"])
	if !strings.Contains(page, "draft") || !strings.Contains(page, "INTERMEDIATE REPORT") {
		t.Errorf("intermediate preview %s", page)
	}

	if page := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/export-templates/preview",
		`{"mission":"`+mission+`","source":"{% if is_intermediate %}draft{% endif %}"}`, 200)["html"]); strings.Contains(page, "draft") ||
		strings.Contains(page, "INTERMEDIATE REPORT") {
		t.Errorf("final preview %s", page)
	}

	// Any caller makes an intermediate report of a mission in any status, with
	// any active template; it is watermarked and recorded in the mission's
	// audit log.
	intermediate := func(missionID, templateID string) *httptest.ResponseRecorder {
		return e.do(false, http.MethodPost, "/api/v1/missions/"+missionID+"/intermediate-report", "application/json",
			strings.NewReader(`{"template":"`+templateID+`"}`))
	}

	rec := intermediate(mission, id)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/pdf" || rec.Body.String() != "%PDF-1.7 generated" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "Fire") {
		t.Fatalf("intermediate report %d %v %s", rec.Code, rec.Header(), rec.Body)
	}

	if p := e.pdf.last(); !strings.Contains(p, "<p>1 Arrived</p><p>2 Wrong</p>") ||
		!strings.Contains(p, "INTERMEDIATE REPORT") || !strings.Contains(p, "created ") {
		t.Errorf("intermediate report page %s", p)
	}

	entries, err := e.audit.List(t.Context(), domain.AuditFilter{EntityType: entityMissions, EntityID: mission, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 1 || entries[0].Action != domain.AuditIntermediateReport || entries[0].Actor != userSvcBackup ||
		entries[0].Changes["template"].New != id || entries[0].Changes["status"].New != "draft" {
		t.Errorf("audit entries %+v", entries)
	}
	// The seeded template renders a mission.
	if rec := intermediate(mission, defaultID); rec.Code != 200 {
		t.Fatalf("default template intermediate report %d %s", rec.Code, rec.Body)
	}

	if p := e.pdf.last(); !strings.Contains(p, "Revoked") || !strings.Contains(p, "typo") {
		t.Errorf("default template page lacks the revoked entry: %s", p)
	}

	expect(t, intermediate(mission, missingID), 422)
	expect(t, intermediate(missingID, id), 422)
	e.json(false, http.MethodPost, "/api/v1/missions/"+mission+"/intermediate-report", `{}`, 400)

	// A template that compiles but fails to render.
	bad := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"Bad","source":"{{ mission.event|date:\"02\" }}"}`, 201)["id"])
	expect(t, intermediate(mission, bad), 422)

	e.json(false, http.MethodPatch, "/api/v1/export-templates/"+id, `{"name":"x"}`, 403)

	if v := e.json(true, http.MethodPatch, "/api/v1/export-templates/"+id, `{"name":"Shorter"}`, 200); v[fieldName] != "Shorter" || v["source"] == "" {
		t.Errorf("patched %v", v)
	}

	e.json(true, http.MethodDelete, "/api/v1/export-templates/"+id, "", 204)
	e.json(false, http.MethodGet, "/api/v1/export-templates/"+id, "", 404)
	expect(t, intermediate(mission, id), 422)
}

func TestReportEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	tpl := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"T","source":"{{ mission.event }}"}`, 201)["id"])
	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])
	create := `{"mission":"` + mission + `","template":"` + tpl + `"}`

	// Reports are made of done or closed missions only.
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/reports", create, 409), "done or closed")
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"done"}`, 200)
	e.json(false, http.MethodPost, "/api/v1/reports", `{"mission":"`+mission+`","template":"`+missingID+`"}`, 422)

	own := e.json(false, http.MethodPost, "/api/v1/reports", create, 201)
	ownID := testutil.As[string](t, own["id"])

	data, _ := own["data"].(map[string]any)
	if own["created_by"] != userSvcBackup || own["signed"] != nil || own["mission"] != mission || own["template"] != tpl ||
		testutil.As[map[string]any](t, data["mission"])["event"] != "Fire" || data["exported_by"] != "Backup service" {
		t.Fatalf("created %v", own)
	}

	adminReport := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/reports", create, 201)["id"])

	// Others see only the reports they created or sign; the admin group all.
	if list := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/reports", "", 200)["reports"]); len(list) != 1 ||
		testutil.As[map[string]any](t, list[0])["id"] != ownID || testutil.As[map[string]any](t, list[0])["data"] != nil {
		t.Errorf("own list %v", list)
	}

	if list := testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/reports?mission="+mission, "", 200)["reports"]); len(list) != 2 {
		t.Errorf("admin list %v", list)
	}

	e.json(false, http.MethodGet, "/api/v1/reports/"+adminReport, "", 404)
	e.json(false, http.MethodGet, "/api/v1/reports/"+adminReport+"/pdf", "", 404)
	e.json(false, http.MethodGet, "/api/v1/reports?signed=maybe", "", 400)
	e.json(false, http.MethodGet, "/api/v1/reports?mission=x", "", 400)

	// The creator or the admin group shares a report with users and groups,
	// who read it and its PDF but neither share nor sign it.
	if own["shared_users"] == nil || len(testutil.As[[]any](t, own["shared_users"])) != 0 || len(testutil.As[[]any](t, own["shared_groups"])) != 0 {
		t.Errorf("unshared %v", own)
	}

	shares := "/api/v1/reports/" + adminReport + "/shares"
	e.json(false, http.MethodPut, shares, `{"users":[],"groups":[]}`, 404)
	wantDetail(t, e.json(true, http.MethodPut, shares, `{"users":["`+missingID+`"],"groups":[]}`, 422), "does not exist")
	wantDetail(t, e.json(true, http.MethodPut, shares, `{"users":[],"groups":[" "]}`, 400), "group name")
	e.json(true, http.MethodPut, shares, `{"users":[]}`, 400)

	sh := e.json(true, http.MethodPut, shares, `{"users":["`+svcID+`","`+svcID+`"],"groups":[" ops "]}`, 200)
	if u, g := testutil.As[[]any](t, sh["shared_users"]), testutil.As[[]any](t, sh["shared_groups"]); len(u) != 1 || u[0] != svcID || len(g) != 1 || g[0] != "ops" {
		t.Errorf("shared %v", sh)
	}

	e.json(false, http.MethodGet, "/api/v1/reports/"+adminReport, "", 200)

	if rec := e.do(false, http.MethodGet, "/api/v1/reports/"+adminReport+"/pdf", "", nil); rec.Code != 200 {
		t.Errorf("shared pdf %d", rec.Code)
	}

	if list := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/reports", "", 200)["reports"]); len(list) != 2 {
		t.Errorf("list with a shared report %v", list)
	}

	wantDetail(t, e.json(false, http.MethodPut, shares, `{"users":[],"groups":[]}`, 403), "creator")
	e.json(true, http.MethodPut, shares, `{"users":[],"groups":["backup"]}`, 200)

	if list := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/reports", "", 200)["reports"]); len(list) != 2 {
		t.Errorf("list with a report shared with a group %v", list)
	}

	e.json(true, http.MethodPut, shares, `{"users":[],"groups":[]}`, 200)
	e.json(false, http.MethodGet, "/api/v1/reports/"+adminReport, "", 404)
	e.json(false, http.MethodPut, "/api/v1/reports/"+ownID+"/shares", `{"users":["`+jdoeID+`"],"groups":[]}`, 200)

	rec := e.do(false, http.MethodGet, "/api/v1/reports/"+ownID+"/pdf", "", nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/pdf" || rec.Body.String() != "%PDF-1.7 generated" {
		t.Fatalf("pdf %d %s", rec.Code, rec.Body)
	}

	e.json(false, http.MethodGet, "/api/v1/reports/"+ownID+"/signed-pdf", "", 404)

	now := time.Now().UTC().Format(time.RFC3339)
	sign := func(asAdmin bool, id, signing, pdf string, status int) map[string]any {
		t.Helper()
		ct, body := multipartSigning(t, signing, pdf)

		return expect(t, e.do(asAdmin, http.MethodPost, "/api/v1/reports/"+id+"/signed", ct, body), status)
	}
	valid := `{"signatures":[{"user_id":"` + jdoeID + `","signed_at":"` + now + `"},{"name":" Jane Roe ","signed_at":"` + now + `"}],"note":" ok "}`
	sign(false, adminReport, valid, "%PDF-1.7 signed", 404)
	wantDetail(t, sign(false, ownID, valid, "not a pdf", 415), "PDF")
	wantDetail(t, sign(false, ownID, `{"signatures":[],"note":""}`, "%PDF-1.7 signed", 400), "at least one signature")
	wantDetail(t, sign(false, ownID, `{"signatures":[{"user_id":"`+jdoeID+`","name":"x","signed_at":"`+now+`"}]}`, "%PDF-1.7 signed", 400), "either a user")
	wantDetail(t, sign(false, ownID, `{"signatures":[{"user_id":"`+missingID+`","signed_at":"`+now+`"}]}`, "%PDF-1.7 signed", 422), "does not exist")
	wantDetail(t, sign(false, ownID, `{"signatures":[{"name":"x","signed_at":"2020-01-01T00:00:00Z"}]}`, "%PDF-1.7 signed", 400), "signing time")
	_, body := multipartSigning(t, valid, "%PDF-1.7 signed")
	expect(t, e.do(false, http.MethodPost, "/api/v1/reports/"+ownID+"/signed", "application/json", body), 415)

	signed := testutil.As[map[string]any](t, sign(false, ownID, valid, "%PDF-1.7 signed", 200)["signed"])

	sigs := testutil.As[[]any](t, signed["signatures"])
	if signed["note"] != "ok" || signed["uploaded_by"] != userSvcBackup || len(sigs) != 2 ||
		testutil.As[map[string]any](t, sigs[0])["user_id"] != jdoeID || testutil.As[map[string]any](t, sigs[1])["user_id"] != nil ||
		testutil.As[map[string]any](t, sigs[1])[fieldName] != "Jane Roe" {
		t.Errorf("signed %v", signed)
	}

	wantDetail(t, sign(true, ownID, valid, "%PDF-1.7 again", 409), "already signed")

	if rec := e.do(false, http.MethodGet, "/api/v1/reports/"+ownID+"/signed-pdf", "", nil); rec.Code != 200 || rec.Body.String() != "%PDF-1.7 signed" {
		t.Errorf("signed pdf %d %s", rec.Code, rec.Body)
	}

	// The admin group signs any report.
	sign(true, adminReport, `{"signatures":[{"name":"Jane Roe","signed_at":"`+now+`"}]}`, "%PDF-1.7 signed", 200)

	var list struct {
		Reports []map[string]any `json:"reports"`
	}

	rec = e.do(true, http.MethodGet, "/api/v1/reports?signed=false", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Reports) != 0 {
		t.Errorf("unsigned %s", rec.Body)
	}
}

func TestReportContents(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const source = `{{ mission.event }}{{ signature("lead") }}{% for f in embeds %}[{{ f.name }}]{% endfor %}`

	fields := `[{"name":"lead","label":" Einsatzleitung ","user_id":"` + jdoeID + `","required":true},{"name":"doctor","label":"Notärztin"}]`

	// Template embeds and fields are checked.
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates",
		`{"name":"x","source":"","embeds":{"files":true,"file_types":["`+missingID+`"]}}`, 422), "file_types")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates",
		`{"name":"x","source":"","embeds":{"files":true,"media_types":["*/*"]}}`, 400), "media_types")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates",
		`{"name":"x","source":"","signature_fields":[{"name":"a b","label":"x"}]}`, 400), "signature_fields")
	e.json(true, http.MethodPost, "/api/v1/export-templates",
		`{"name":"x","source":"","signature_fields":[{"name":"a","label":"x","user_id":"`+missingID+`"}]}`, 422)

	tpl := e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"Signed","source":`+strconv.Quote(source)+
		`,"embeds":{"logbook":true,"tasks":true,"media_types":["image/*"]},"signature_fields":`+fields+`}`, 201)
	tplID := testutil.As[string](t, tpl["id"])

	embeds := testutil.As[map[string]any](t, tpl["embeds"])
	got := testutil.As[[]any](t, tpl["signature_fields"])
	lead := testutil.As[map[string]any](t, got[0])

	if embeds["logbook"] != true || embeds["files"] != false || len(testutil.As[[]any](t, embeds["media_types"])) != 0 ||
		len(got) != 2 || lead["label"] != "Einsatzleitung" || lead["user_id"] != jdoeID || lead["required"] != true {
		t.Fatalf("template %v", tpl)
	}

	// A patch changes one list and keeps the other.
	patched := e.json(true, http.MethodPatch, "/api/v1/export-templates/"+tplID, `{"embeds":{"logbook":true,"tasks":true}}`, 200)
	if len(testutil.As[[]any](t, patched["signature_fields"])) != 2 {
		t.Fatalf("patched %v", patched)
	}

	// File types are a join table: set, kept by another patch, cleared.
	ft := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/file-types", `{"name":"Scan"}`, 201)["id"])
	fileTypes := func(v map[string]any) []any {
		t.Helper()

		return testutil.As[[]any](t, testutil.As[map[string]any](t, v["embeds"])["file_types"])
	}

	if v := e.json(true, http.MethodPatch, "/api/v1/export-templates/"+tplID,
		`{"embeds":{"logbook":true,"tasks":true,"files":true,"file_types":["`+ft+`"]}}`, 200); len(fileTypes(v)) != 1 || fileTypes(v)[0] != ft {
		t.Fatalf("file types %v", v)
	}

	if v := e.json(true, http.MethodPatch, "/api/v1/export-templates/"+tplID, `{"name":"Signed"}`, 200); len(fileTypes(v)) != 1 {
		t.Fatalf("file types after a rename %v", v)
	}

	if v := e.json(true, http.MethodPatch, "/api/v1/export-templates/"+tplID, `{"embeds":{"logbook":true,"tasks":true}}`, 200); len(fileTypes(v)) != 0 {
		t.Fatalf("file types cleared %v", v)
	}

	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])

	// The preview places the fields and lists the embeds.
	page := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/export-templates/preview",
		`{"mission":"`+mission+`","source":`+strconv.Quote(source)+`,"embeds":{"logbook":true},"signature_fields":`+fields+`}`, 200)["html"])
	if !strings.Contains(page, `href="https://signature.tmd.invalid/lead"`) || !strings.Contains(page, `data-field="doctor"`) ||
		!strings.Contains(page, "[logbook.json]") {
		t.Errorf("preview %s", page)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates/preview",
		`{"mission":"`+mission+`","source":"{{ signature(\"nobody\") }}"}`, 422), "nobody")

	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"done"}`, 200)

	report := e.json(false, http.MethodPost, "/api/v1/reports", `{"mission":"`+mission+`","template":"`+tplID+`"}`, 201)
	reportID := testutil.As[string](t, report["id"])

	files := testutil.As[[]any](t, report["embeds"])
	rf := testutil.As[[]any](t, report["signature_fields"])

	if len(files) != 2 || testutil.As[map[string]any](t, files[0])[fieldName] != "logbook.json" ||
		len(rf) != 2 || testutil.As[map[string]any](t, rf[0])["signed"] != false {
		t.Fatalf("report %v", report)
	}

	// The required field must be signed; the signatures follow from the
	// signed fields.
	sign := func(pdf string, status int) map[string]any {
		t.Helper()

		content, err := os.ReadFile("../../infrastructure/pdfform/testdata/" + pdf)
		if err != nil {
			t.Fatal(err)
		}

		ct, body := multipartSigning(t, `{"signatures":[],"note":""}`, string(content))

		return expect(t, e.do(false, http.MethodPost, "/api/v1/reports/"+reportID+"/signed", ct, body), status)
	}
	wantDetail(t, sign("report.pdf", 400), "is not signed")

	signed := sign("report-signed-lead.pdf", 200)
	sigs := testutil.As[[]any](t, testutil.As[map[string]any](t, signed["signed"])["signatures"])
	rf = testutil.As[[]any](t, signed["signature_fields"])
	lead = testutil.As[map[string]any](t, rf[0])

	if len(sigs) != 1 || testutil.As[map[string]any](t, sigs[0])["user_id"] != jdoeID ||
		lead["signed"] != true || lead["signer_name"] != "Erika Muster" || lead["signed_at"] != "2026-12-21T13:30:00.000Z" ||
		testutil.As[map[string]any](t, rf[1])["signed"] != false {
		t.Errorf("signed %v", signed)
	}

	if got := e.json(false, http.MethodGet, "/api/v1/reports/"+reportID, "", 200); len(testutil.As[[]any](t, got["signature_fields"])) != 2 {
		t.Errorf("read back %v", got)
	}
}
