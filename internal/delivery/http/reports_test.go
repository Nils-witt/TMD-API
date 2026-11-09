package http_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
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
	seeded := e.json(false, http.MethodGet, "/api/v1/export-templates", "", 200)["export_templates"].([]any)
	if len(seeded) != 1 || seeded[0].(map[string]any)["name"] != "Mission report" {
		t.Fatalf("seeded templates %v", seeded)
	}
	defaultID := seeded[0].(map[string]any)["id"].(string)

	const body = `{"name":"Short","source":"<h1>{{ mission.event }}</h1>{% for e in entries %}<p>{{ e.number }} {{ e.text }}</p>{% endfor %}"}`
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/export-templates", body, 403), "missing required group")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"x","source":"{% if %}"}`, 400), "template")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"x","source":"{% include \"a.html\" %}"}`, 400), "template")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates", `{"source":""}`, 400), "name is required")
	tpl := e.json(true, http.MethodPost, "/api/v1/export-templates", body, 201)
	id := tpl["id"].(string)
	if tpl["created_by"] != "jdoe" {
		t.Errorf("created %v", tpl)
	}

	mission := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire <b>3rd</b> floor"}`, 201)["id"].(string)
	e.json(false, http.MethodPost, "/api/v1/log-entries", `{"mission":"`+mission+`","text":"Arrived"}`, 201)
	revoked := e.json(false, http.MethodPost, "/api/v1/log-entries", `{"mission":"`+mission+`","text":"Wrong"}`, 201)
	e.json(false, http.MethodPost, "/api/v1/log-entries/"+revoked["entry"].(map[string]any)["id"].(string)+"/revoke", `{"reason":"typo"}`, 200)

	// Preview is for the admin group; output is escaped.
	e.json(false, http.MethodPost, "/api/v1/export-templates/preview", `{"mission":"`+mission+`","source":""}`, 403)
	page := e.json(true, http.MethodPost, "/api/v1/export-templates/preview", `{"mission":"`+mission+`","source":"{{ mission.event }}|{{ entries|length }}"}`, 200)["html"].(string)
	if !strings.Contains(page, "Fire &lt;b&gt;3rd&lt;/b&gt; floor|2") || !strings.Contains(page, "Content-Security-Policy") {
		t.Errorf("preview %s", page)
	}
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/export-templates/preview", `{"mission":"`+missingID+`","source":""}`, 422), "mission")

	// The preview of an intermediate report carries the flag and the watermark.
	page = e.json(true, http.MethodPost, "/api/v1/export-templates/preview",
		`{"mission":"`+mission+`","source":"{% if is_intermediate %}draft{% endif %}","is_intermediate":true}`, 200)["html"].(string)
	if !strings.Contains(page, "draft") || !strings.Contains(page, "INTERMEDIATE REPORT") {
		t.Errorf("intermediate preview %s", page)
	}
	if page := e.json(true, http.MethodPost, "/api/v1/export-templates/preview",
		`{"mission":"`+mission+`","source":"{% if is_intermediate %}draft{% endif %}"}`, 200)["html"].(string); strings.Contains(page, "draft") ||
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
	entries, err := e.audit.List(t.Context(), domain.AuditFilter{EntityType: "missions", EntityID: mission, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Action != domain.AuditIntermediateReport || entries[0].Actor != "svc-backup" ||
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
	bad := e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"Bad","source":"{{ mission.event|date:\"02\" }}"}`, 201)["id"].(string)
	expect(t, intermediate(mission, bad), 422)

	e.json(false, http.MethodPatch, "/api/v1/export-templates/"+id, `{"name":"x"}`, 403)
	if v := e.json(true, http.MethodPatch, "/api/v1/export-templates/"+id, `{"name":"Shorter"}`, 200); v["name"] != "Shorter" || v["source"] == "" {
		t.Errorf("patched %v", v)
	}
	e.json(true, http.MethodDelete, "/api/v1/export-templates/"+id, "", 204)
	e.json(false, http.MethodGet, "/api/v1/export-templates/"+id, "", 404)
	expect(t, intermediate(mission, id), 422)
}

func TestReportEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	tpl := e.json(true, http.MethodPost, "/api/v1/export-templates", `{"name":"T","source":"{{ mission.event }}"}`, 201)["id"].(string)
	mission := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"].(string)
	create := `{"mission":"` + mission + `","template":"` + tpl + `"}`

	// Reports are made of done or closed missions only.
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/reports", create, 409), "done or closed")
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"done"}`, 200)
	e.json(false, http.MethodPost, "/api/v1/reports", `{"mission":"`+mission+`","template":"`+missingID+`"}`, 422)

	own := e.json(false, http.MethodPost, "/api/v1/reports", create, 201)
	ownID := own["id"].(string)
	data, _ := own["data"].(map[string]any)
	if own["created_by"] != "svc-backup" || own["signed"] != nil || own["mission"] != mission || own["template"] != tpl ||
		data["mission"].(map[string]any)["event"] != "Fire" || data["exported_by"] != "Backup service" {
		t.Fatalf("created %v", own)
	}
	adminReport := e.json(true, http.MethodPost, "/api/v1/reports", create, 201)["id"].(string)

	// Others see only the reports they created or sign; the admin group all.
	if list := e.json(false, http.MethodGet, "/api/v1/reports", "", 200)["reports"].([]any); len(list) != 1 ||
		list[0].(map[string]any)["id"] != ownID || list[0].(map[string]any)["data"] != nil {
		t.Errorf("own list %v", list)
	}
	if list := e.json(true, http.MethodGet, "/api/v1/reports?mission="+mission, "", 200)["reports"].([]any); len(list) != 2 {
		t.Errorf("admin list %v", list)
	}
	e.json(false, http.MethodGet, "/api/v1/reports/"+adminReport, "", 404)
	e.json(false, http.MethodGet, "/api/v1/reports/"+adminReport+"/pdf", "", 404)
	e.json(false, http.MethodGet, "/api/v1/reports?signed=maybe", "", 400)
	e.json(false, http.MethodGet, "/api/v1/reports?mission=x", "", 400)

	// The creator or the admin group shares a report with users and groups,
	// who read it and its PDF but neither share nor sign it.
	if own["shared_users"] == nil || len(own["shared_users"].([]any)) != 0 || len(own["shared_groups"].([]any)) != 0 {
		t.Errorf("unshared %v", own)
	}
	shares := "/api/v1/reports/" + adminReport + "/shares"
	e.json(false, http.MethodPut, shares, `{"users":[],"groups":[]}`, 404)
	wantDetail(t, e.json(true, http.MethodPut, shares, `{"users":["`+missingID+`"],"groups":[]}`, 422), "does not exist")
	wantDetail(t, e.json(true, http.MethodPut, shares, `{"users":[],"groups":[" "]}`, 400), "group name")
	e.json(true, http.MethodPut, shares, `{"users":[]}`, 400)
	sh := e.json(true, http.MethodPut, shares, `{"users":["`+svcID+`","`+svcID+`"],"groups":[" ops "]}`, 200)
	if u, g := sh["shared_users"].([]any), sh["shared_groups"].([]any); len(u) != 1 || u[0] != svcID || len(g) != 1 || g[0] != "ops" {
		t.Errorf("shared %v", sh)
	}
	e.json(false, http.MethodGet, "/api/v1/reports/"+adminReport, "", 200)
	if rec := e.do(false, http.MethodGet, "/api/v1/reports/"+adminReport+"/pdf", "", nil); rec.Code != 200 {
		t.Errorf("shared pdf %d", rec.Code)
	}
	if list := e.json(false, http.MethodGet, "/api/v1/reports", "", 200)["reports"].([]any); len(list) != 2 {
		t.Errorf("list with a shared report %v", list)
	}
	wantDetail(t, e.json(false, http.MethodPut, shares, `{"users":[],"groups":[]}`, 403), "creator")
	e.json(true, http.MethodPut, shares, `{"users":[],"groups":["backup"]}`, 200)
	if list := e.json(false, http.MethodGet, "/api/v1/reports", "", 200)["reports"].([]any); len(list) != 2 {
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

	signed := sign(false, ownID, valid, "%PDF-1.7 signed", 200)["signed"].(map[string]any)
	sigs := signed["signatures"].([]any)
	if signed["note"] != "ok" || signed["uploaded_by"] != "svc-backup" || len(sigs) != 2 ||
		sigs[0].(map[string]any)["user_id"] != jdoeID || sigs[1].(map[string]any)["user_id"] != nil ||
		sigs[1].(map[string]any)["name"] != "Jane Roe" {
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
