package conversation_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestAgentFileOwner(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	resolve := func(o domain.FileOwner, provision bool, want error) domain.FileOwner {
		t.Helper()
		actual, err := h.s.Store.FileOwner(ctx, o, provision)
		if !errors.Is(err, want) {
			t.Fatal(err, want)
		}
		return actual
	}
	actor := domain.FileOwner{Tenant: h.c.Tenant, User: h.req.User, Role: "end-user"}
	if resolve(actor, true, nil) != actor {
		t.Fatal("end-user id not retained")
	}
	actor.User = h.req.Session
	user := resolve(actor, true, nil)
	if user.User != h.req.User {
		t.Fatal(user)
	}
	actor.Conversation = uuid.NewString()
	resolve(actor, true, domain.ErrFileUser)
	actor.Conversation = ""
	actor.User = ""
	actor.Role = ""
	anonymous := resolve(actor, true, nil)
	if anonymous.User == "" || resolve(actor, true, nil) != anonymous || h.count("end_users") != 2 {
		t.Fatal(anonymous)
	}
	actor.User = uuid.NewString()
	ids := make(chan string, 8)
	for range cap(ids) {
		go func() {
			o, err := h.s.Store.FileOwner(ctx, actor, true)
			if err != nil {
				t.Error(err)
			}
			ids <- o.User
		}()
	}
	for range cap(ids) {
		if id := <-ids; id == actor.User || id != resolve(actor, true, nil).User {
			t.Fatal(id)
		}
	}
	if h.count("end_users") != 3 {
		t.Fatal("duplicate session")
	}
	account := domain.FileOwner{Tenant: h.c.Tenant, User: h.c.Account, Role: "account"}
	resolve(account, true, nil)
	nope := account
	nope.Tenant = uuid.NewString()
	resolve(nope, false, domain.ErrFileTenant)
	nope = account
	nope.User = uuid.NewString()
	resolve(nope, false, domain.ErrFileUser)
	file := knowledge.Upload{ID: uuid.NewString(), Actor: account.User, Tenant: account.Tenant, Name: "r.txt", Media: "text/plain", Size: 4, Key: "tools/test"}
	if err := h.s.Store.SaveGrantedFile(ctx, account, file); err != nil {
		t.Fatal(err)
	}
	h.exec("DELETE FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2", account.Tenant, account.User)
	file.ID = uuid.NewString()
	if err := h.s.Store.SaveGrantedFile(ctx, account, file); !errors.Is(err, domain.ErrFileGrant) || h.count("tool_files") != 1 {
		t.Fatal(err)
	}
}

func (h *host) fileRequest(action string, body obj, status int) obj {
	h.t.Helper()
	data := h.inner("agent/files/"+action+"-request", "test-inner", body, status)
	var result obj
	if err := json.Unmarshal(data, &result); err != nil {
		h.t.Fatal(err)
	}
	return result
}

func (h *host) sendFile(uri, name, media, content string, status int) obj {
	h.t.Helper()
	var buffer bytes.Buffer
	wc := multipart.NewWriter(&buffer)
	part, err := wc.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`}, "Content-Type": {media}})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err = io.WriteString(part, content); err != nil {
		h.t.Fatal(err)
	}
	if err = wc.Close(); err != nil {
		h.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), "POST", h.c.URL+uri, &buffer)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", wc.FormDataContentType())
	resp, err := h.c.Client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var result obj
	if err = json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != status {
		h.t.Fatal(err, resp.StatusCode, result)
	}
	return result
}

func TestAgentFileTransfers(t *testing.T) {
	h := newHost(t, greeting)
	turn, c := h.callbackTurn(agentSoul)
	const name = "计划&报告.txt"
	request := obj{"tenant_id": c.Tenant, "user_id": c.User, "user_from": c.Role, "conversation_id": turn.Conversation, "filename": name, "mimetype": "text/plain", "max_size": 6}
	uri := h.fileRequest("upload", request, 200)["upload_uri"].(string)
	if !strings.HasPrefix(uri, "/files/upload/for-plugin?") || strings.Contains(uri, name) {
		t.Fatal("bad upload ticket")
	}
	h.sendFile(uri, name, "text/plain", "too big", 413)
	h.sendFile(uri, "different.txt", "text/plain", "hi", 403)
	h.sendFile(uri, name, "image/jpeg", "hi", 403)
	h.sendFile(strings.Replace(uri, "max_size=6", "max_size=60", 1), name, "text/plain", "hi", 403)
	h.sendFile(strings.Replace(uri, c.User, h.c.Account, 1), name, "text/plain", "hi", 403)
	if h.count("tool_files") != 0 {
		t.Fatal("stored rejected content")
	}
	created := h.sendFile(uri, name, "text/plain", "原文", 201)
	if created["user_id"] != turn.User || created["tenant_id"] != turn.Tenant || created["size"] != float64(6) || created["extension"] != ".txt" || created["conversation_id"] != turn.Conversation || h.count("tool_files") != 1 {
		t.Fatal(created)
	}
	mapping := obj{"transfer_method": "tool_file", "reference": created["reference"]}
	download := obj{"tenant_id": c.Tenant, "user_id": c.User, "user_from": c.Role, "invoke_from": c.Origin, "file": mapping, "for_frontend": false}
	result := h.fileRequest("download", download, 200)
	link := result["download_uri"].(string)
	if !strings.HasPrefix(link, "/files/tools/"+created["id"].(string)+".txt?") || result["filename"] != name || result["mime_type"] != "text/plain" || result["size"] != float64(6) {
		t.Fatal(result)
	}
	resp := h.request("GET", link, nil, 200)
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(b) != "原文" {
		t.Fatal(err, string(b))
	}
	mapping["reference"] = created["id"]
	h.fileRequest("download", download, 400)
	mapping["reference"] = created["reference"]
	other := uuid.NewString()
	h.exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service-api','other')`, other, c.Tenant, c.App)
	download["user_id"] = other
	if denied := h.fileRequest("download", download, 404); denied["code"] != "file_not_accessible" {
		t.Fatal(denied)
	}
	download["user_id"] = c.User
	h.exec("UPDATE tool_files SET agent_run_id=$1 WHERE id=$2", uuid.NewString(), created["id"])
	h.fileRequest("download", download, 404)
	_ = h.request("GET", link, nil, 404).Body.Close()
	request["user_id"], request["user_from"], request["conversation_id"] = h.c.Account, "account", nil
	account := h.fileRequest("upload", request, 200)["upload_uri"].(string)
	h.exec("DELETE FROM tenant_account_joins WHERE account_id=$1 AND tenant_id=$2", h.c.Account, c.Tenant)
	h.sendFile(account, name, "text/plain", "hi", 403)
	if rejected := h.fileRequest("upload", request, 404); rejected["code"] != "user_not_found" {
		t.Fatal(rejected)
	}
	request["tenant_id"] = uuid.NewString()
	if rejected := h.fileRequest("upload", request, 404); rejected["code"] != "tenant_not_found" {
		t.Fatal(rejected)
	}
}

func TestPluginToolFiles(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	user, err := h.s.ResolvePluginUser(ctx, h.c.Tenant, "plugin-caller")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := h.s.Workflows.PluginTools(user.Tenant, user.User, h.s.Store)
	if err != nil {
		t.Fatal(err)
	}
	f, err := rt.Files.Store(ctx, "result.txt", "text/plain", []byte("文本"))
	if err != nil {
		t.Fatal(err)
	}
	ref := map[string]any{"transfer_method": "tool_file", "reference": f.Reference}
	saved, err := rt.ResolveFile(ctx, ref)
	if err != nil || saved.RelatedID() != f.RelatedID() || !strings.Contains(saved.URL, "/files/tools/") {
		t.Fatal(err)
	}
	b, err := rt.Files.Load(ctx, saved, 100)
	if err != nil || string(b) != "文本" {
		t.Fatal(err, string(b))
	}
	other, err := h.s.Workflows.PluginTools(h.c.Tenant, h.req.User, h.s.Store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.ResolveFile(ctx, ref); err == nil {
		t.Fatal("another end user read plugin output")
	}
	account, err := h.s.Workflows.PluginTools(h.c.Tenant, h.c.Account, h.s.Store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := account.Files.Store(ctx, "x.txt", "text/plain", []byte("x")); err == nil {
		t.Fatal("account treated as end user")
	}
	if h.count("tool_files") != 1 {
		t.Fatal("unexpected file count")
	}
}
