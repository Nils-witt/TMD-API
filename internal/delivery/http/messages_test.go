package http_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/testutil"
)

// messagesPath is the collection of the messages.
const messagesPath = "/api/v1/messages"

// TestMessageEndpoints walks through the chat as one scenario: each subtest
// builds on the state the ones before left.
//
//nolint:paralleltest // subtests build on each other's state and run in order.
func TestMessageEndpoints(t *testing.T) {
	t.Parallel()
	env := newEntityEnv(t)

	const path = messagesPath
	// The functions, sessions, messages and tags the subtests share.
	var (
		lead, medic, logFn, mute string
		leadS, medicS, logS      string
		first, second            map[string]any
		firstID, supply          string
	)

	t.Run("chat is off until the admin turns it on", func(t *testing.T) {
		e := env.in(t)

		off := e.json(true, http.MethodPost, path, `{"to":["`+missingID+`"],"priority":1,"text":"x"}`, 403)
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

		if v := e.json(true, http.MethodPut, "/api/v1/message-settings", `{"priority_labels":[" Flash ","Urgent","Normal","Low"],"global_chat_enabled":true}`, 200); v["global_chat_enabled"] != true || testutil.As[[]any](t, v["priority_labels"])[0] != "Flash" {
			t.Fatalf("settings %v", v)
		}
	})

	t.Run("only receiving functions are addressed", func(t *testing.T) {
		// Always CC needs receiving, and clearing receiving clears it.
		e := env.in(t)
		e.json(true, http.MethodPost, "/api/v1/user-functions", `{"name":"Bad","always_cc":true}`, 400)
		lead = messageFunction(e, `{"name":"Lead","can_receive_messages":true}`, `["messages.view","messages.send"]`)
		medic = messageFunction(e, `{"name":"Medic","can_receive_messages":true}`, `["messages.view"]`)
		logFn = messageFunction(e, `{"name":"Log","can_receive_messages":true,"always_cc":true}`, `["messages.view_all"]`)

		mute = messageFunction(e, `{"name":"Mute"}`, `["messages.view"]`)
		if v := e.json(true, http.MethodPatch, "/api/v1/user-functions/"+mute, `{"can_receive_messages":true,"always_cc":true}`, 200); v["always_cc"] != true {
			t.Fatalf("always cc %v", v)
		}

		if v := e.json(true, http.MethodPatch, "/api/v1/user-functions/"+mute, `{"can_receive_messages":false}`, 200); v["always_cc"] != false {
			t.Fatalf("cleared %v", v)
		}

		receivers := testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/message-receivers", "", 200)["receivers"])
		if len(receivers) != 3 || testutil.As[map[string]any](t, receivers[0])[fieldName] != "Lead" || testutil.As[map[string]any](t, receivers[1])["always_cc"] != true {
			t.Fatalf("receivers %v", receivers)
		}
	})

	t.Run("invalid messages are refused", func(t *testing.T) {
		e := env.in(t)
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
	})

	t.Run("always-CC functions are added once and never for themselves", func(t *testing.T) {
		e := env.in(t)
		first = e.json(true, http.MethodPost, path, `{"to":["`+lead+`","`+medic+`"],"priority":2,"text":"Need water"}`, 201)

		firstID = testutil.As[string](t, first["id"])
		if rc := testutil.As[[]any](t, first["receivers"]); len(rc) != 3 || testutil.As[map[string]any](t, rc[2])["kind"] != "cc" ||
			testutil.As[map[string]any](t, testutil.As[map[string]any](t, rc[2])["function"])["id"] != logFn ||
			testutil.As[map[string]any](t, first["sender"])["id"] != "all" || first["acknowledged"] != false {
			t.Fatalf("first %v", first)
		}

		second = e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"cc":["`+logFn+`"],"priority":4,"text":"FYI"}`, 201)
		if rc := testutil.As[[]any](t, second["receivers"]); len(rc) != 2 {
			t.Fatalf("second %v", second)
		}
	})

	t.Run("each session sees its own boxes", func(t *testing.T) {
		e := env.in(t)
		leadS = e.startSession(false, lead, "")
		medicS = e.startSession(false, medic, "")

		logS = e.startSession(false, logFn, "")
		if n := countMessages(e, leadS, "", 200); n != 2 {
			t.Errorf("lead inbox %d", n)
		}

		if n := countMessages(e, leadS, "?unacknowledged=true", 200); n != 2 {
			t.Errorf("lead unacknowledged %d", n)
		}

		if n := countMessages(e, leadS, "?box=sent", 200); n != 0 {
			t.Errorf("lead sent %d", n)
		}

		countMessages(e, leadS, "?box=all", 403)
		countMessages(e, leadS, "?box=nope", 400)

		if n := countMessages(e, medicS, "", 200); n != 1 {
			t.Errorf("medic inbox %d", n)
		}

		e.json(false, http.MethodGet, path+"/"+testutil.As[string](t, second["id"]), "", 404, sessionHeader, medicS)

		if n := countMessages(e, logS, "?box=all", 200); n != 2 {
			t.Errorf("log all %d", n)
		}
	})

	t.Run("each To function acknowledges once, CC receivers do not", func(t *testing.T) {
		e := env.in(t)
		e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 403, sessionHeader, logS)

		acked := e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 200, sessionHeader, leadS)
		if a := testutil.As[map[string]any](t, acked["acknowledgements"]); a["acknowledged"] != 1.0 || a["total"] != 2.0 || acked["acknowledged"] != false {
			t.Fatalf("acknowledged %v", acked)
		}

		if rc := testutil.As[map[string]any](t, testutil.As[[]any](t, acked["receivers"])[0]); rc["acknowledged_by"] != userSvcBackup || rc["acknowledged_at"] == nil {
			t.Fatalf("receiver %v", rc)
		}

		e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 409, sessionHeader, leadS)

		if v := e.json(false, http.MethodPost, path+"/"+firstID+"/acknowledge", "", 200, sessionHeader, medicS); v["acknowledged"] != true {
			t.Fatalf("all acknowledged %v", v)
		}

		if n := countMessages(e, leadS, "?unacknowledged=true", 200); n != 1 {
			t.Errorf("lead unacknowledged after %d", n)
		}
	})

	t.Run("only the tags change", func(t *testing.T) {
		// A scope's tags are its sessions', global ones the admin's.
		e := env.in(t)
		e.json(false, http.MethodPatch, path+"/"+firstID, `{"text":"changed"}`, 400, sessionHeader, leadS)
		e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"Weather","color":"#00FF00","global":true}`, 403, sessionHeader, leadS)

		global := e.json(true, http.MethodPost, "/api/v1/message-tags", `{"name":"Weather","color":"#00FF00","global":true}`, 201)
		if global["color"] != "#00ff00" || global[scopeGlobal] != true {
			t.Fatalf("global tag %v", global)
		}

		e.json(false, http.MethodPatch, "/api/v1/message-tags/"+testutil.As[string](t, global["id"]), `{"name":"Rain"}`, 403, sessionHeader, leadS)
		e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"Supply","color":"red"}`, 400, sessionHeader, leadS)
		supply = testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"Supply","color":"#ff0000"}`, 201, sessionHeader, leadS)["id"])
		e.json(false, http.MethodPost, "/api/v1/message-tags", `{"name":"supply","color":"#ff0000"}`, 409, sessionHeader, leadS)

		tagged := e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":["`+supply+`","`+testutil.As[string](t, global["id"])+`","`+supply+`"]}`, 200, sessionHeader, leadS)
		if tags := testutil.As[[]any](t, tagged["tags"]); len(tags) != 2 || tags[0] != supply {
			t.Fatalf("tags %v", tagged)
		}

		if n := countMessages(e, leadS, "?tag="+supply, 200); n != 1 {
			t.Errorf("tagged %d", n)
		}
	})

	t.Run("a deleted tag stays on its messages but cannot be added again", func(t *testing.T) {
		e := env.in(t)
		e.json(false, http.MethodDelete, "/api/v1/message-tags/"+supply, "", 204, sessionHeader, leadS)

		if v := e.json(false, http.MethodGet, path+"/"+firstID, "", 200, sessionHeader, leadS); len(testutil.As[[]any](t, v["tags"])) != 2 {
			t.Errorf("tags after delete %v", v)
		}

		if tags := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/message-tags?deleted=true", "", 200, sessionHeader, leadS)["message_tags"]); len(tags) != 2 {
			t.Errorf("tags with deleted %v", tags)
		}

		if tags := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/message-tags", "", 200, sessionHeader, leadS)["message_tags"]); len(tags) != 1 {
			t.Errorf("active tags %v", tags)
		}

		e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":["`+supply+`"]}`, 200, sessionHeader, leadS)
		e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":[]}`, 200, sessionHeader, leadS)
		e.json(false, http.MethodPatch, path+"/"+firstID, `{"tags":["`+supply+`"]}`, 422, sessionHeader, leadS)
	})

	t.Run("a scope has its own chat flag and messages", func(t *testing.T) {
		e := env.in(t)

		scope := e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"North"}`, 201)
		if scope["chat_enabled"] != false {
			t.Fatalf("scope %v", scope)
		}

		scopeID := testutil.As[string](t, scope["id"])

		e.json(true, http.MethodPost, "/api/v1/file-types", `{"name":"x","chat_enabled":true}`, 400)
		northLead := e.startSession(false, lead, scopeID)
		e.json(false, http.MethodPost, path, `{"to":["`+medic+`"],"priority":1,"text":"North"}`, 403, sessionHeader, northLead)

		if v := e.json(true, http.MethodPatch, "/api/v1/scopes/"+scopeID, `{"chat_enabled":true}`, 200); v["chat_enabled"] != true {
			t.Fatalf("enabled %v", v)
		}

		north := e.json(false, http.MethodPost, path, `{"to":["`+medic+`"],"priority":1,"text":"North"}`, 201, sessionHeader, northLead)
		if north["scope"] != scopeID || testutil.As[map[string]any](t, north["sender"])[fieldName] != "Lead" || north["created_by"] != userSvcBackup {
			t.Fatalf("north %v", north)
		}

		e.json(false, http.MethodGet, path+"/"+testutil.As[string](t, north["id"]), "", 404, sessionHeader, logS)
		e.json(false, http.MethodPost, path, `{"to":["`+medic+`"],"priority":1,"text":"x","tags":["`+supply+`"]}`, 422, sessionHeader, northLead)
	})

	t.Run("sending needs messages.send and reading a session", func(t *testing.T) {
		e := env.in(t)
		e.json(false, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x"}`, 403, sessionHeader, medicS)
		e.json(false, http.MethodGet, path, "", 403)
	})

	t.Run("transmission ways are kept by name after deletion", func(t *testing.T) {
		// Seeded and managed by admins.
		e := env.in(t)
		if first["transmission_way"] != nil {
			t.Fatalf("no transmission way %v", first["transmission_way"])
		}

		ways := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/transmission-ways?limit=100", "", 200)["transmission_ways"])

		seeded := map[string]string{}
		for _, w := range ways {
			seeded[testutil.As[string](t, testutil.As[map[string]any](t, w)[fieldName])] = testutil.As[string](t, testutil.As[map[string]any](t, w)["id"])
		}

		if seeded["Tetra"] == "" || seeded["Email"] == "" || seeded["Melder"] == "" {
			t.Fatalf("seeded ways %v", ways)
		}

		e.json(false, http.MethodPost, "/api/v1/transmission-ways", `{"name":"Fax"}`, 403)
		fax := e.json(true, http.MethodPost, "/api/v1/transmission-ways", `{"name":"Fax"}`, 201)
		faxID := testutil.As[string](t, fax["id"])

		e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x","transmission_way":"`+missingID+`"}`, 422)
		e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x","transmission_way":"nope"}`, 422)

		sent := e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"By fax","transmission_way":"`+faxID+`"}`, 201)
		if w, _ := sent["transmission_way"].(map[string]any); w["id"] != faxID || w[fieldName] != "Fax" {
			t.Fatalf("transmission way %v", sent)
		}

		e.json(true, http.MethodDelete, "/api/v1/transmission-ways/"+faxID, "", 204)

		kept := e.json(true, http.MethodGet, path+"/"+testutil.As[string](t, sent["id"]), "", 200)
		if w, _ := kept["transmission_way"].(map[string]any); w[fieldName] != "Fax" {
			t.Fatalf("deleted transmission way %v", kept)
		}

		e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":1,"text":"x","transmission_way":"`+faxID+`"}`, 422)
	})

	t.Run("the origin is optional trimmed text", func(t *testing.T) {
		e := env.in(t)
		if first["origin"] != nil {
			t.Fatalf("no origin %v", first["origin"])
		}

		from := e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"x","origin":"  RTW 1/83-1 "}`, 201)
		if from["origin"] != "RTW 1/83-1" {
			t.Fatalf("origin %v", from["origin"])
		}

		if got := e.json(true, http.MethodGet, path+"/"+testutil.As[string](t, from["id"]), "", 200); got["origin"] != "RTW 1/83-1" {
			t.Fatalf("stored origin %v", got["origin"])
		}

		if blank := e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"x","origin":"  "}`, 201); blank["origin"] != nil {
			t.Fatalf("blank origin %v", blank["origin"])
		}

		e.json(true, http.MethodPost, path, `{"to":["`+lead+`"],"priority":3,"text":"x","origin":"`+strings.Repeat("o", 201)+`"}`, 400)
	})

	t.Run("attachments are images and PDFs matching their extension", func(t *testing.T) {
		e := env.in(t)

		const png, pdf = "\x89PNG\r\n\x1a\nimage", "%PDF-1.7 doc"

		msg := `{"to":["` + lead + `"],"priority":3,"text":"See photo"}`
		ct, body := multipartMessage(t, msg, [2]string{"dir/photo.png", png}, [2]string{"Plan.PDF", pdf})
		withFiles := expect(t, e.do(true, http.MethodPost, path, ct, body), 201)

		files, _ := withFiles["files"].([]any)
		if len(files) != 2 {
			t.Fatalf("files %v", withFiles)
		}

		photo, plan := testutil.As[map[string]any](t, files[0]), testutil.As[map[string]any](t, files[1])
		if photo["filename"] != "photo.png" || photo["content_type"] != "image/png" || photo["size"] != float64(len(png)) ||
			plan["filename"] != "Plan.PDF" || plan["content_type"] != "application/pdf" {
			t.Fatalf("files %v", files)
		}

		rec := e.do(true, http.MethodGet, path+"/"+testutil.As[string](t, withFiles["id"])+"/files/"+testutil.As[string](t, photo["id"]), "", nil)
		if rec.Code != 200 || rec.Body.String() != png || rec.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("download: %d %q %v", rec.Code, rec.Body, rec.Header())
		}

		if plain := e.json(true, http.MethodPost, path, msg, 201); len(testutil.As[[]any](t, plain["files"])) != 0 {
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
	})
}

// messageFunction creates a user function from body with the permissions
// perms, choosable by the services group, and returns its id.
func messageFunction(e entityEnv, body, perms string) string {
	e.t.Helper()
	id := testutil.As[string](e.t, e.json(true, http.MethodPost, "/api/v1/user-functions", body, 201)["id"])
	e.json(true, http.MethodPut, "/api/v1/user-functions/"+id+"/permissions", `{"permissions":`+perms+`}`, 200)
	e.json(true, http.MethodPut, "/api/v1/user-functions/"+id+"/groups", `{"groups":["`+servicesID+`"]}`, 200)

	return id
}

// countMessages lists the messages of query in session, expecting status,
// and returns how many there are.
func countMessages(e entityEnv, session, query string, status int) int {
	e.t.Helper()
	v := e.json(false, http.MethodGet, messagesPath+query, "", status, sessionHeader, session)
	items, _ := v["messages"].([]any)

	return len(items)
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
