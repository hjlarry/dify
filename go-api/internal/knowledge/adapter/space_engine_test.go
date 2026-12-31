package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceEngineEnvironment(t *testing.T) {
	input := []string{"DATABASE_URL=app", "KNOWLEDGE_FS_BACKGROUND_DATABASE_URL=spaces",
		"KNOWLEDGE_FS_CAPABILITY_V2_PRIVATE_KEY_PEM=private", "SECRET_KEY=api", "REDIS_URL=secret",
		"NODE_OPTIONS=other", "DEPLOYMENT_EDITION=CLOUD", "VECTOR_STORE=qdrant", "QDRANT_API_KEY=",
		"PGVECTOR_PASSWORD=other", "KNOWLEDGE_TIDB_BINDING_KEY=other", "KNOWLEDGE_DOCUMENT_COMPILATION_RUNTIME=on",
		"DIFY_INNER_API_KEY=worker", "KNOWLEDGE_BACKGROUND_EXECUTION=embedded", "NODE_ENV=development",
		"DIFY_ROOT_KNOWLEDGE_BACKGROUND_EXECUTION_OVERRIDE=embedded"}
	env := spaceEnvironment(input)
	if !slices.Equal(env, []string{"DATABASE_URL=spaces", "DEPLOYMENT_EDITION=CLOUD", "VECTOR_STORE=qdrant", "QDRANT_API_KEY=", "KNOWLEDGE_DOCUMENT_COMPILATION_RUNTIME=on", "DIFY_INNER_API_KEY=worker", "KNOWLEDGE_BACKGROUND_EXECUTION=celery", "DIFY_ROOT_KNOWLEDGE_BACKGROUND_EXECUTION_OVERRIDE=celery", "NODE_ENV=production"}) {
		t.Fatal("unexpected executor configuration")
	}
	if _, err := NewSpaceEngine(t.Context(), "relative.mjs"); err == nil {
		t.Fatal("accepted a relative executable")
	}
}

// The test binary plays the other end of the pipe without a Node dependency.
func serveSpaceFrames() {
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			Protocol, ID, Operation string
			Delivery                *domain.SpaceDelivery
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.Protocol != spaceIPC || uuid.Validate(req.ID) != nil {
			os.Exit(3)
		}
		result := map[string]any{"outcome": "completed"}
		switch req.Operation {
		case "document.reconcile":
			req.ID = uuid.NewString()
		case "source.schedule":
			fmt.Println(strings.Repeat("X", domain.SpaceFrameBytes))
			continue
		case "document.semantic":
			time.Sleep(time.Minute)
		case "fts.backfill":
			result["outcome"] = "unavailable"
		case "profile.migrate":
			result["outcome"] = "retry"
		case "delivery":
			if req.Delivery == nil || !req.Delivery.Valid() {
				os.Exit(4)
			}
			result["outcome"] = "retry"
			result["runAfter"] = 1730000000000
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": spaceIPC, "id": req.ID, "ok": true, "result": result})
	}
	os.Exit(0)
}

func TestSpaceEngineFrames(t *testing.T) {
	if os.Getenv("GO_SPACE_FRAME_TEST") == "child" {
		serveSpaceFrames()
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e := &SpaceEngine{command: func() *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSpaceEngineFrames$")
		cmd.Env = []string{"GO_SPACE_FRAME_TEST=child"}
		return cmd
	}}
	defer e.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := e.Execute(ctx, "bad", nil); err == nil || e.process != nil {
		t.Fatal("spawned on invalid operation")
	}
	delivery, finish := context.WithCancel(ctx)
	defer finish()
	if r, err := e.Execute(delivery, "document.dispatch", nil); err != nil || r.Outcome != "completed" {
		t.Fatal(r, err)
	}
	finish()
	first := e.process
	if r, err := e.Execute(ctx, "fts.backfill", nil); err != nil || r.Outcome != "unavailable" {
		t.Fatal(r, err)
	}
	d := domain.SpaceDelivery{ID: uuid.NewString(), Type: "document.compile", Payload: map[string]string{"attemptId": uuid.NewString()}, Attempts: 1}
	if r, err := e.Execute(ctx, "delivery", &d); err != nil || r.Outcome != "retry" || *r.RunAfter != 1730000000000 || first != e.process {
		t.Fatal(r, err)
	}
	for _, op := range []string{"document.reconcile", "source.schedule", "profile.migrate"} {
		if _, err := e.Execute(ctx, op, nil); !errors.Is(err, errExecutor) || e.process != nil {
			t.Fatal(op, err)
		}
	}
	short, stop := context.WithTimeout(ctx, 80*time.Millisecond)
	defer stop()
	if _, err := e.Execute(short, "document.semantic", nil); !errors.Is(err, context.DeadlineExceeded) || e.process != nil {
		t.Fatal("expired task", err)
	}
	if r, err := e.Execute(ctx, "document.dispatch", nil); err != nil || r.Outcome != "completed" {
		t.Fatal("restart", err)
	}
}
