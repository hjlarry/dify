package conversation_test

import (
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (c parentClient) uploadTicket(authority obj, session, name, media string, size int) string {
	c.t.Helper()
	req := obj{"tenant_id": c.owner.Tenant, "user_id": c.owner.User, "user_from": c.owner.Role, "conversation_id": session, "agent_call_authority": authority, "filename": name, "mimetype": media, "max_size": size}
	uri := c.fileRequest("upload", req, 200)["upload_uri"].(string)
	if !strings.HasPrefix(uri, "/files/agent-call/upload?ticket=") {
		c.t.Fatal("wrong URI")
	}
	return uri
}

func (c parentClient) downloadTicket(authority obj, ref string, status int) obj {
	c.t.Helper()
	return c.fileRequest("download", obj{"tenant_id": c.owner.Tenant, "user_id": c.owner.User, "user_from": c.owner.Role, "invoke_from": "service-api", "agent_call_authority": authority, "file": obj{"transfer_method": "tool_file", "reference": ref}, "for_frontend": false}, status)
}

func (h *host) readTicket(uri, want string) {
	h.t.Helper()
	resp := h.request("GET", uri, nil, 200)
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != want || resp.Header.Get("Cache-Control") != "private, no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		h.t.Fatal("unexpected attachment", err, resp.Header)
	}
}

// spec: agent-v2-agent-stub/reject-an-invalid-configuration-file-download
func TestAgentCallFileTransfers(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.connectAgent(nil)
	c := h.temporaryClient(agentSoul)
	parent := obj{"run_id": c.native, "capability": c.capability}
	w, _, child := c.prepareChild(true)
	c.bindChild(w, child)
	const name = "结果.txt"
	const mime = "text/plain"
	upload := c.uploadTicket(child, w.Record.Context, name, mime, 6)
	invalid := c.uploadTicket(child, w.Record.Context, "fake.png", "image/png", 1024)
	for _, content := range []string{"not an image", "<!doctype html><title>Sign in</title>private-marker"} {
		if got := h.sendFile(invalid, "fake.png", "image/png", content, 415); got["code"] != "unsupported_media_type" || got["message"] != "material_type_not_supported" || len(got) != 3 {
			t.Fatal(got)
		}
	}
	if got := h.sendFile(upload, name, mime, "too big", 413); got["code"] != "request_entity_too_large" || got["message"] != "material_size_exceeded" {
		t.Fatal(got)
	}
	if got := h.sendFile(upload, name, "image/png", "abc", 403); got["code"] != "forbidden" || got["message"] != "permission_denied" {
		t.Fatal(got)
	}
	h.sendFile(upload, "other.txt", mime, "abc", 403)
	h.sendFile(upload+"x", name, mime, "abc", 403)
	if h.count("tool_files") != 0 {
		t.Fatal("bad upload persisted")
	}
	receipt := h.sendFile(upload, name, mime, "原文", 201)
	ref := receipt["reference"].(string)
	if got := h.sendFile(upload, name, mime, "原文", 201); got["id"] != receipt["id"] {
		t.Fatal("duplicate upload")
	}
	h.sendFile(upload, name, mime, "覆盖", 403)
	if h.count("tool_files") != 1 {
		t.Fatal("invalid retry persisted")
	}
	c.downloadTicket(nil, ref, 404)
	c.downloadTicket(parent, ref, 403)
	c.downloadTicket(obj{"run_id": child["run_id"], "call_id": w.ID, "dispatch_token": uuid.NewString()}, ref, 403)
	download := c.downloadTicket(child, ref, 200)
	uri := download["download_uri"].(string)
	if download["allow_model_media"] != false || download["filename"] != name || download["size"] != float64(6) {
		t.Fatal("metadata")
	}
	h.readTicket(uri, "原文")
	_ = h.request("GET", uri+"x", nil, 403).Body.Close()
	_ = h.request("GET", strings.Replace(upload, "/upload?", "/download?", 1), nil, 403).Body.Close()
	parentUpload := c.uploadTicket(parent, c.owner.Conversation, name, mime, 6)
	parentRef := h.sendFile(parentUpload, name, mime, "父级", 201)["reference"].(string)
	if c.downloadTicket(parent, parentRef, 200)["allow_model_media"] != true {
		t.Fatal("producer cannot use media")
	}
	c.downloadTicket(child, parentRef, 403)
	reply := obj{"call_id": w.ID, "idempotency_key": "more", "input": "summary", "material_ids": []string{parentRef}, "proactive": true}
	if got := c.op("supplement", reply); got["sequence"] != float64(1) {
		t.Fatal(got)
	}
	h.readTicket(c.downloadTicket(child, parentRef, 200)["download_uri"].(string), "父级")
	c.child(child, "publish_artifact", obj{"reference": ref}, 200)
	delivered := c.downloadTicket(parent, ref, 200)
	if delivered["allow_model_media"] != false {
		t.Fatal("delivery became own model input")
	}
	if err := c.s.Workflows.Runs.StopCall(t.Context(), w.Parent, w.ID, "parent_stopped"); err != nil {
		t.Fatal(err)
	}
	h.sendFile(upload, name, mime, "原文", 403)
	_ = h.request("GET", uri, nil, 403).Body.Close()
	h.readTicket(delivered["download_uri"].(string), "原文")
}

func TestAgentReplyDeliveries(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	h.credentials()
	h.connectAgent(nil)
	h.req.Origin, h.req.Role, h.req.User, h.req.Session = "explore", "account", h.c.Account, ""
	c := h.temporaryClient(agentSoul)
	w, _, auth := c.prepareChild(true)
	c.bindChild(w, auth)
	const name = "随附.txt"
	upload := c.uploadTicket(auth, w.Record.Context, name, "text/plain", 10)
	f := h.sendFile(upload, name, "text/plain", "document", 201)
	c.child(auth, "publish_artifact", obj{"reference": f["reference"]}, 200)
	if err := h.s.Workflows.Runs.FinishCall(ctx, w.CallPermit, run.CallTerminal{Key: "native:1", Status: "succeeded", Output: true}); err != nil {
		t.Fatal(err)
	}
	h.exec("UPDATE messages SET status='normal',error=NULL WHERE id=$1", c.owner.Message)
	cards := func(n int) []obj {
		t.Helper()
		page, err := h.s.Messages(ctx, h.req.Caller, c.owner.Conversation, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		items := page["data"].([]obj)
		if len(items) != 1 {
			t.Fatal("bad history length", len(items))
		}
		exchanges, ok := items[0]["agent_calls"].([]run.CallExchange)
		if !ok || len(exchanges) != 1 || exchanges[0].ID != w.ID {
			t.Fatal("missing temporary handoff", len(exchanges))
		}
		files := items[0]["message_files"].([]obj)
		if len(files) != n {
			t.Fatalf("got %d cards want %d", len(files), n)
		}
		return files
	}
	cards(0)
	offer := c.op("wait", obj{"call_id": w.ID})
	if offer["delivery_token"] == nil {
		t.Fatal(offer)
	}
	cards(0)
	saved := obj{"layers": obj{"agent_call": obj{"run_id": c.native, "receipts": []obj{{"call_id": w.ID, "delivery_token": offer["delivery_token"]}}}}}
	if err := h.s.Workflows.Runs.AckCallSnapshot(ctx, w.Parent, c.native, saved); err != nil {
		t.Fatal(err)
	}
	if err := h.s.Workflows.Runs.CloseCallParent(ctx, w.Parent); err != nil {
		t.Fatal(err)
	}
	item := cards(1)[0]
	if item["id"] != f["id"] || item["belongs_to"] != "assistant" || item["filename"] != name || item["upload_file_id"] != nil || item["type"] != "document" {
		t.Fatal("wrong history card")
	}
	url := strings.TrimPrefix(item["url"].(string), h.s.Workflows.Knowledge.Files.BaseURL)
	if !strings.HasPrefix(url, "/files/agent-call/download?ticket=reply.") {
		t.Fatal("unscoped download")
	}
	h.readTicket(url, "document")
	h.exec("UPDATE messages SET error='generation failed' WHERE id=$1", c.owner.Message)
	cards(0)
	_ = h.request("GET", url, nil, 403).Body.Close()
	h.exec("UPDATE messages SET error=NULL WHERE id=$1", c.owner.Message)
	h.exec("UPDATE conversations SET is_deleted=true WHERE id=$1", c.owner.Conversation)
	_ = h.request("GET", url, nil, 403).Body.Close()
}
