package conversation_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestAgentCallbackMedia(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	turn, c := h.callbackTurn(agentSoul)
	a, err := h.s.Store.AgentAccess(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	id, err := nodes.NativeProvider(a.Soul.Model)
	if err != nil || id.String() != "langgenius/demo/demo" {
		t.Fatal(id, err)
	}
	tools, err := h.s.Workflows.MessageTools(turn.ToolExecution(), h.s.Store)
	if err != nil {
		t.Fatal(err)
	}
	file, err := tools.Files.Store(ctx, "reference.jpg", "image/jpeg", []byte("binary"))
	if err != nil {
		t.Fatal(err)
	}
	ref := "dify-file://tool_file/" + engine.FileReference(file.RelatedID())
	convert := func(e run.Execution, uri, media, kind string, want error) obj {
		t.Helper()
		parts := []any{obj{"type": kind, "url": uri, "mime_type": media, "format": "jpg", "detail": "low", "base64_data": "forged"}, obj{"url": "https://example.test/a", "unknown": true}}
		messages := []obj{{"role": "user", "opaque": "preserved", "content": parts}}
		if err := h.s.Workflows.ResolveAgentMedia(ctx, e, workflow.ModelMedia{}, messages); !errors.Is(err, want) {
			t.Fatal(uri, err, want)
		}
		if messages[0]["opaque"] != "preserved" || parts[1].(obj)["unknown"] != true {
			t.Fatal(messages)
		}
		return parts[0].(obj)
	}
	part := convert(a.Execution, ref, "image/jpg", "image", nil)
	if part["base64_data"] != base64.StdEncoding.EncodeToString([]byte("binary")) || part["url"] != "" || part["detail"] != "low" {
		t.Fatal(part)
	}
	for _, uri := range []string{ref + "?url=forged", ref + "#bad", "dify-file://tool_file/" + file.RelatedID(), "dify-file://remote_url/" + engine.FileReference(file.RelatedID())} {
		convert(a.Execution, uri, "image/jpeg", "image", run.ErrAgentRequest)
	}
	convert(a.Execution, ref, "audio/mpeg", "audio", run.ErrAgentRequest)
	convert(a.Execution, ref, "image/jpg", "document", run.ErrAgentRequest)
	wrong := a.Execution
	wrong.Owner.User = uuid.NewString()
	convert(wrong, ref, "image/jpeg", "image", run.ErrAgentRequest)
	wrong = a.Execution
	wrong.Owner.Conversation = uuid.NewString()
	convert(wrong, ref, "image/jpeg", "image", run.ErrAgentRequest)
}

func TestAgentProducerMedia(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.connectAgent(nil)
	c := h.parentClient()
	p := c.owner
	authority := obj{"run_id": c.native, "capability": c.capability}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := pngData.String()
	ticket := c.uploadTicket(authority, p.Conversation, "picture.png", "image/png", len(data))
	ref := h.sendFile(ticket, "picture.png", "image/png", data, 201)["reference"].(string)
	if c.downloadTicket(authority, ref, 200)["allow_model_media"] != true {
		t.Fatal("model relay unavailable")
	}
	caller := domain.AgentCaller{Tenant: p.Tenant, App: p.App, User: p.User, Role: p.Role, Conversation: p.Conversation, Agent: p.Agent, Snapshot: p.Config.Snapshot, Origin: h.req.Origin}
	test := func(native, file string, want error) {
		t.Helper()
		req := agentModelRequest(caller)
		req.Caller.AgentRun = native
		req.Target.Messages = []obj{{"role": "user", "content": []any{obj{"type": "image", "format": "png", "mime_type": "image/png", "url": "dify-file://tool_file/" + file}}}}
		r, err := h.s.PrepareAgentModel(t.Context(), req)
		if !errors.Is(err, want) {
			t.Fatal(err, want)
		}
		if err == nil {
			part := r.Messages[0]["content"].([]any)[0].(obj)
			if part["base64_data"] != base64.StdEncoding.EncodeToString([]byte(data)) || part["url"] != "" {
				t.Fatal("managed bytes were not relayed")
			}
		}
	}
	test(c.native, ref, nil)
	test(uuid.NewString(), ref, run.ErrAgentRequest)
	w, _, child := c.prepareChild(false)
	c.bindChild(w, child)
	ticket = c.uploadTicket(child, w.Record.Context, "child.png", "image/png", len(data))
	other := h.sendFile(ticket, "child.png", "image/png", data, 201)["reference"].(string)
	test(c.native, other, run.ErrAgentRequest)
	c.child(child, "publish_artifact", obj{"reference": other}, 200)
	if c.downloadTicket(authority, other, 200)["allow_model_media"] != false {
		t.Fatal("delivery granted model access")
	}
	test(c.native, other, run.ErrAgentRequest)
	test(c.native, ref, nil)
	if err := h.s.Workflows.Runs.CloseCallParent(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	test(c.native, ref, run.ErrAgentRequest)
}
