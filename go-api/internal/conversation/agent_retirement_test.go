package conversation_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type failedRemoval struct {
	blob.Store
	key string
}

func (s failedRemoval) Remove(ctx context.Context, key string) error {
	if key == s.key {
		return fs.ErrPermission
	}
	return s.Store.Remove(ctx, key)
}

func TestAgentStagedFileRetirement(t *testing.T) {
	for _, temporary := range []bool{false, true} {
		t.Run(map[bool]string{true: "temporary", false: "dify"}[temporary], func(t *testing.T) {
			h := newHost(t, greeting)
			h.credentials()
			h.connectAgent(nil)
			ctx := t.Context()
			wf := h.s.Workflows
			var c parentClient
			if temporary {
				c = h.temporaryClient(agentSoul)
			} else {
				c = h.parentClient()
			}
			w, _, child := c.prepareChild(temporary)
			c.bindChild(w, child)
			files := &wf.Knowledge.Files
			objects := files.Objects
			parent := obj{"run_id": c.native, "capability": c.capability}
			upload := func(name string, auth obj, session string) (string, string) {
				t.Helper()
				uri := c.uploadTicket(auth, session, name, "text/plain", 16)
				r := h.sendFile(uri, name, "text/plain", "原文", 201)
				u, err := files.Store.ToolFile(ctx, c.owner.Tenant, r["id"].(string))
				if err != nil {
					t.Fatal(err)
				}
				return r["reference"].(string), u.Key
			}
			_, root := upload("parent.txt", parent, c.owner.Conversation)
			ref, sent := upload("sent.txt", child, w.Record.Context)
			_, pending := upload("draft.txt", child, w.Record.Context)
			retryRef, retry := upload("retry.txt", child, w.Record.Context)
			_, shared := upload("shared.txt", child, w.Record.Context)
			_, unknown := c.stageTool(child["run_id"].(string))
			h.exec(`INSERT INTO tool_files(id,tenant_id,user_id,name,mimetype,file_key,size) VALUES($1,$2,$3,'copy.txt','text/plain',$4,6)`, uuid.NewString(), c.owner.Tenant, c.owner.User, shared)
			c.child(child, "publish_artifact", obj{"reference": ref}, 200)
			if _, n, err := wf.RetireCallFiles(ctx, ""); err != nil || n != 0 {
				t.Fatal("live cleanup", n, err)
			}
			if err := wf.Runs.FinishCall(ctx, w.CallPermit, run.CallTerminal{Key: "native:1", Status: "succeeded", Output: true}); err != nil {
				t.Fatal(err)
			}
			files.Objects = failedRemoval{Store: objects, key: retry}
			if next, n, err := wf.RetireCallFiles(ctx, ""); !errors.Is(err, fs.ErrPermission) || n != 1 || next != "" {
				t.Fatal("partial cleanup", n, err)
			}
			files.Objects = objects
			retryID, _ := run.MaterialID(retryRef)
			if _, err := files.Store.ToolFile(ctx, c.owner.Tenant, retryID); err != nil {
				t.Fatal("lost retry metadata", err)
			}
			if _, err := objects.Read(ctx, pending, 10); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("staged object retained", err)
			}
			result := make(chan int, 2)
			for range 2 {
				go func() {
					_, n, err := wf.RetireCallFiles(ctx, "")
					if err != nil {
						t.Error(err)
					}
					result <- n
				}()
			}
			if n := <-result + <-result; n != 1 {
				t.Fatal("duplicate cleanup", n)
			}
			if _, err := files.Store.ToolFile(ctx, c.owner.Tenant, retryID); err == nil {
				t.Fatal("retry metadata retained")
			}
			if _, err := objects.Read(ctx, retry, 10); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			for _, key := range []string{sent, root, unknown, shared} {
				if _, err := objects.Read(ctx, key, 10); err != nil {
					t.Fatal("protected file deletion", err)
				}
			}
			h.readTicket(c.downloadTicket(parent, ref, 200)["download_uri"].(string), "原文")
		})
	}
}
