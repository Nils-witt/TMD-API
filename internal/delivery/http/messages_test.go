package http_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestMessageEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// The chat is off by default; the admin turns it on for Global.
	off := e.json(true, http.MethodPost, "/api/v1/messages", `{"to":["`+missingID+`"],"priority":1,"text":"x"}`, 403)
	if off["type"] != "urn:universam:problem:chat-disabled" {
		t.Fatalf("disabled chat %v", off)
	}
	settings := e.json(false, http.MethodGet, "/api/v1/message-settings", "", 200)
	if labels, _ := settings["priority_labels"].([]any); len(labels) != 4 || labels[0] != "I" || settings["global_chat_enabled"] != false {
		t.Fatalf("default settings %v", settings)
	}
	e.json(false, http.MethodPut, "/api/v1/message-settings", `{"priority_labels":["A","B","C","D"],"global_chat_enabled":true}`, 403)
	e.json(true, http.MethodPut, "/api/v1/message-settings", `{"priority_labels":["A","B"],"global_chat_enabled":true}`, 400)
	e.json(true, http.MethodPut, "/api/v1/message-settings", `{"priority_labels":["A"," ","C","D"],"global_chat_enabled":true}`, 400)
	if v := e.json(true, http.MethodPut, "/api/v1/message-settings", `{"priority_labels":[" Flash ","Urgent","Normal","Low"],"global_chat_enabled":true}`, 200); v["global_chat_enabled"] != true || v["priority_labels"].([]any)[0] != "Flash" {
		t.Fatalf("settings %v", v)
	}

	// Functions: only those that can receive are addressed; always CC needs
	// receiving, and clearing receiving clears it.
	function := func(body string, perms string) string {
		t.Helper()
		id := e.json(true, http.MethodPost, "/api/v1/user-functions", body, 201)["id"].(string)
		e.json(true, http.MethodPut, "/api/v1/user-functions/"+id+"/permissions", `{"permissions":`+perms+`}`, 200)
		e.json(true, http.MethodPut, "/api/v1/user-functions/"+id+"/groups", `{"groups":["`+servicesID+`"]}`, 200)
		return id
	}
	e.json(true, http.MethodPost, "/api/v1/user-functions", `{"name":"Bad","always_cc":true}`, 400)
	lead := function(`{"name":"Lead","can_receive_messages":true}`, `["messages.view","messages.send"]`)
	medic := function(`{"name":"Medic","can_receive_messages":true}`, `["messages.view"]`)
	logFn := function(`{"name":"Log","can_receive_messages":true,"always_cc":true}`, `["messages.view_all"]`)
	mute := function(`{"name":"Mute"}`, `["messages.view"]`)
	if v := e.json(true, http.MethodPatch, "/api/v1/user-functions/"+mute, `{"can_receive_messages":true,"always_cc":true}`, 200); v["always_cc"] != true {
		t.Fatalf("always cc %v", v)
	}
	if v := e.json(true, http.MethodPatch, "/api/v1/user-functions/"+mute, `{"can_receive_messages":false}`, 200); v["always_cc"] != false {
		t.Fatalf("cleared %v", v)
	}

	receivers := e.json(true, http.MethodGet, "/api/v1/message-receivers", "", 200)["receivers"].([]any)
	if len(receivers) != 3 || receivers[0].(map[string]any)["name"] != "Lead" || receivers[1].(map[string]any)["always_cc"] != true {
		t.Fatalf("receivers %v", receivers)
	}

	const path = "/api/v1/messages"
	for _, body := range []string{
		`{"to":[],"priority":1,"text":"x"}`,
		`{"to":["` + lead + `"],"priority":5,"text":"x"}`,
		`{"to":["` + lead + `"],"priority":1,"text":"  "}`,
		`{"to":["` + mute + `"],"priority":1,"text":"x"}`,
		`{"to":["all"],"priority":1,"text":"x"}`,
		`{"to":["` + lead + `"],"cc":["` + lead + `"],"priority":1,"text":"x"}`,
	} {
		e.json(true, http.MethodPost, path, body, 400)
	}
	e.json(true, http.MethodPost, path, `{"to":["`+missingID+`"],"priority":1,"text":"x"}`, 422)
	e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x","tags":["`+missingID+`"]}`, 422)

	// Always-CC functions are added once and never for themselves.
	first := e.json(true, http.MethodPost, path, `{"to":["`+lead+`","`+medic+`"],"priority":2,"text":"Need water"}`, 201)
	firstID := first["id"].(string)
	if rc := first["receivers"].([]any); len(rc) != 3 || rc[2].(map[string]any)["kind"] != "cc" ||
		rc[2].(map[string]any)["function"].(map[string]any)["id"] != logFn ||
		first["sender"].(map[string]any)["id"] != "all" || first["acknowledged"] != false {
		t.Fatalf("first %v", first)
	}
	second := e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"cc":["`+logFn+`"],"priority":4,"text":"FYI"}`, 201)
	if rc := second["receivers"].([]any); len(rc) != 2 {
		t.Fatalf("second %v", second)
	}

	leadS := e.startSession(false, lead, "")
	medicS := e.startSession(false, medic, "")
	logS := e.startSession(false, logFn, "")
	count := func(session, query string, status int) int {
		t.Helper()
		v := e.json(false, http.MethodGet, path+query, "", status, sessionHeader, session)
		items, _ := v["messages"].([]any)
		return len(items)
	}
	if n := count(leadS, "", 200); n != 2 {
		t.Errorf("lead inbox %d", n)
	}
	if n := count(leadS, "?unacknowledged=true", 200); n != 2 {
		t.Errorf("lead unacknowledged %d", n)
	}
	if n := count(leadS, "?box=sent", 200); n != 0 {
		t.Errorf("lead sent %d", n)
	}
	count(leadS, "?box=all", 403)
	count(leadS, "?box=nope", 400)
	if n := count(medicS, "", 200); n != 1 {
		t.Errorf("medic inbox %d", n)
	}
	e.json(false, http.MethodGet, path+"/"+second["id"].(string), "", 404, sessionHeader, medicS)
	if n := count(logS, "?box=all", 200); n != 2 {
		t.Errorf("log all %d", n)
	}

	// Each To function acknowledges once; CC receivers do not.
	e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 403, sessionHeader, logS)
	acked := e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 200, sessionHeader, leadS)
	if a := acked["acknowledgements"].(map[string]any); a["acknowledged"] != 1.0 || a["total"] != 2.0 || acked["acknowledged"] != false {
		t.Fatalf("acknowledged %v", acked)
	}
	if rc := acked["receivers"].([]any)[0].(map[string]any); rc["acknowledged_by"] != "svc-backup" || rc["acknowledged_at"] == nil {
		t.Fatalf("receiver %v", rc)
	}
	e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 409, sessionHeader, leadS)
	if v := e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 200, sessionHeader, medicS); v["acknowledged"] != true {
		t.Fatalf("all acknowledged %v", v)
	}
	if n := count(leadS, "?unacknowledged=true", 200); n != 1 {
		t.Errorf("lead unacknowledged after %d", n)
	}

	// Only the tags change; a scope's tags are its sessions', global ones
	// the admin's.
	e.json(false, http.MethodPatch, path+"/"+firstID, `{"text":"changed"}`, 400, sessionHeader, leadS)
	e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"Weather","color":"#00FF00","global":true}`, 403, sessionHeader, leadS)
	global := e.json(true, http.MethodPost, "/api/v1/message-tags", `{"name":"Weather","color":"#00FF00","global":true}`, 201)
	if global["color"] != "#00ff00" || global["global"] != true {
		t.Fatalf("global tag %v", global)
	}
	e.json(false, http.MethodPatch, "/api/v1/message-tags/"+global["id"].(string), `{"name":"Rain"}`, 403, sessionHeader, leadS)
	e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"Supply","color":"red"}`, 400, sessionHeader, leadS)
	supply := e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"Supply","color":"#ff0000"}`, 201, sessionHeader, leadS)["id"].(string)
	e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"supply","color":"#ff0000"}`, 409, sessionHeader, leadS)
	tagged := e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":["`+supply+`","`+global["id"].(string)+`","`+supply+`"]}`, 200, sessionHeader, leadS)
	if tags := tagged["tags"].([]any); len(tags) != 2 || tags[0] != supply {
		t.Fatalf("tags %v", tagged)
	}
	if n := count(leadS, "?tag="+supply, 200); n != 1 {
		t.Errorf("tagged %d", n)
	}
	// A deleted tag stays on the message and is listed on request.
	e.json(false, http.MethodDelete, "/api/v1/message-tags/"+supply, "", 204, sessionHeader, leadS)
	if v := e.json(false, http.MethodGet, path+"/"+firstID, "", 200, sessionHeader, leadS); len(v["tags"].([]any)) != 2 {
		t.Errorf("tags after delete %v", v)
	}
	if tags := e.json(false, http.MethodGet, "/api/v1/message-tags?deleted=true", "", 200, sessionHeader, leadS)["message_tags"].([]any); len(tags) != 2 {
		t.Errorf("tags with deleted %v", tags)
	}
	if tags := e.json(false, http.MethodGet, "/api/v1/message-tags", "", 200, sessionHeader, leadS)["message_tags"].([]any); len(tags) != 1 {
		t.Errorf("active tags %v", tags)
	}
	// It may stay, but once removed it cannot be added again.
	e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":["`+supply+`"]}`, 200, sessionHeader, leadS)
	e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":[]}`, 200, sessionHeader, leadS)
	e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":["`+supply+`"]}`, 422, sessionHeader, leadS)

	// A scope has its own chat flag and messages.
	scope := e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"North"}`, 201)
	if scope["chat_enabled"] != false {
		t.Fatalf("scope %v", scope)
	}
	scopeID := scope["id"].(string)
	e.json(true, http.MethodPost, "/api/v1/file-types", `{"name":"x","chat_enabled":true}`, 400)
	northLead := e.startSession(false, lead, scopeID)
	e.json(false, http.MethodPost, path, `{"to":["`+medic+`"],"priority":1,"text":"North"}`, 403, sessionHeader, northLead)
	if v := e.json(true, http.MethodPatch, "/api/v1/scopes/"+scopeID, `{"chat_enabled":true}`, 200); v["chat_enabled"] != true {
		t.Fatalf("enabled %v", v)
	}
	north := e.json(false, http.MethodPost, path, `{"to":["`+medic+`"],"priority":1,"text":"North"}`, 201, sessionHeader, northLead)
	if north["scope"] != scopeID || north["sender"].(map[string]any)["name"] != "Lead" || north["created_by"] != "svc-backup" {
		t.Fatalf("north %v", north)
	}
	e.json(false, http.MethodGet, path+"/"+north["id"].(string), "", 404, sessionHeader, logS)
	e.json(false, http.MethodPost, path, `{"to":["`+medic+`"],"priority":1,"text":"x","tags":["`+supply+`"]}`, 422, sessionHeader, northLead)

	// Without messages.send nothing is sent; without a session nothing read.
	e.json(false, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x"}`, 403, sessionHeader, medicS)
	e.json(false, http.MethodGet, path, "", 403)

	if first["transmission_way"] != nil {
		t.Fatalf("no transmission way %v", first["transmission_way"])
	}

	// Transmission ways: seeded, managed by admins, kept by name on messages
	// after deletion.
	ways := e.json(false, http.MethodGet, "/api/v1/transmission-ways?limit=100", "", 200)["transmission_ways"].([]any)
	seeded := map[string]string{}
	for _, w := range ways {
		seeded[w.(map[string]any)["name"].(string)] = w.(map[string]any)["id"].(string)
	}
	if seeded["Tetra"] == "" || seeded["Email"] == "" || seeded["Melder"] == "" {
		t.Fatalf("seeded ways %v", ways)
	}
	e.json(false, http.MethodPost, "/api/v1/transmission-ways", `{"name":"Fax"}`, 403)
	fax := e.json(true, http.MethodPost, "/api/v1/transmission-ways", `{"name":"Fax"}`, 201)
	faxID := fax["id"].(string)
	e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x","transmission_way":"`+missingID+`"}`, 422)
	e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x","transmission_way":"nope"}`, 422)
	sent := e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"By fax","transmission_way":"`+faxID+`"}`, 201)
	if w, _ := sent["transmission_way"].(map[string]any); w["id"] != faxID || w["name"] != "Fax" {
		t.Fatalf("transmission way %v", sent)
	}
	e.json(true, http.MethodDelete, "/api/v1/transmission-ways/"+faxID, "", 204)
	kept := e.json(true, http.MethodGet, path+"/"+sent["id"].(string), "", 200)
	if w, _ := kept["transmission_way"].(map[string]any); w["name"] != "Fax" {
		t.Fatalf("deleted transmission way %v", kept)
	}
	e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x","transmission_way":"`+faxID+`"}`, 422)

	// Origin: optional free text, trimmed, blank for none.
	if first["origin"] != nil {
		t.Fatalf("no origin %v", first["origin"])
	}
	from := e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"x","origin":"  RTW 1/83-1 "}`, 201)
	if from["origin"] != "RTW 1/83-1" {
		t.Fatalf("origin %v", from["origin"])
	}
	if got := e.json(true, http.MethodGet, path+"/"+from["id"].(string), "", 200); got["origin"] != "RTW 1/83-1" {
		t.Fatalf("stored origin %v", got["origin"])
	}
	if blank := e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"x","origin":"  "}`, 201); blank["origin"] != nil {
		t.Fatalf("blank origin %v", blank["origin"])
	}
	e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"x","origin":"`+strings.Repeat("o", 201)+`"}`, 400)

	// Attachments: images and PDFs only, the content matching the extension.
	const png, pdf = "\x89PNG\r\n\x1a\nimage", "%PDF-1.7 doc"
	msg := `{"to":["` + lead + `"],"priority":3,"text":"See photo"}`
	ct, body := multipartMessage(t, msg, [2]string{"dir/photo.png", png}, [2]string{"Plan.PDF", pdf})
	withFiles := expect(t, e.do(true, http.MethodPost, path, ct, body), 201)
	files, _ := withFiles["files"].([]any)
	if len(files) != 2 {
		t.Fatalf("files %v", withFiles)
	}
	photo, plan := files[0].(map[string]any), files[1].(map[string]any)
	if photo["filename"] != "photo.png" || photo["content_type"] != "image/png" || photo["size"] != float64(len(png)) ||
		plan["filename"] != "Plan.PDF" || plan["content_type"] != "application/pdf" {
		t.Fatalf("files %v", files)
	}
	rec := e.do(true, http.MethodGet, path+"/"+withFiles["id"].(string)+"/files/"+photo["id"].(string), "", nil)
	if rec.Code != 200 || rec.Body.String() != png || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("download: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	if plain := e.json(true, http.MethodPost, path, msg, 201); len(plain["files"].([]any)) != 0 {
		t.Fatalf("no files %v", plain["files"])
	}
	for _, files := range [][][2]string{
		{{"notes.txt", "hello"}},
		{{"photo.png", "not an image"}},
		{{"photo.png", pdf}},
		{{"noext", png}},
		slices.Repeat([][2]string{{"p.png", png}}, 11),
	} {
		ct, body := multipartMessage(t, msg, files...)
		expect(t, e.do(true, http.MethodPost, path, ct, body), 400)
	}
	ct, body = multipartMessage(t, `{"to":["`+lead+`"],"priority":3}`, [2]string{"p.png", png})
	expect(t, e.do(true, http.MethodPost, path, ct, body), 400)
}

// multipartMessage builds a message request with one files part per file
// (name -> content).
func multipartMessage(t *testing.T, message string, files ...[2]string) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("message", message); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		part, err := w.CreateFormFile("files", f[0])
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte(f[1]))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), &buf
}
