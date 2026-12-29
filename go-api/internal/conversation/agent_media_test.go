package conversation_test

import (
	"encoding/base64"
	"errors"
	"testing"

	"github.com/google/uuid"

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
		if err := h.s.Workflows.ResolveAgentMedia(ctx, e, nil, messages); !errors.Is(err, want) {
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
