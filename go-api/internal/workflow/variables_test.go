package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const bootstrapEnv = `{
 "key":{"id":"env-id","name":"token","value_type":"secret","value":"sealed","selector":["sys","query"]},
 "n":{"name":"n","value_type":"number","value":0},
 "s":{"name":"s","value_type":"string","value":""},
 "model":{"name":"model","value_type":"llm","value":{"name":" chat ","provider":"demo","mode":"chat","completion_params":null}}
}`

func TestRunPoolBootstrap(t *testing.T) {
	p, err := Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}}],"edges":[]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	decrypt := func(ctx context.Context, tenant, cipher string) (string, error) {
		calls.Add(1)
		if cipher != "sealed" || tenant == "" {
			return "", errors.New("bad binding")
		}
		return tenant + " plaintext", ctx.Err()
	}
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			owner := fmt.Sprintf("tenant%d", i%2)
			query := fmt.Sprint(i)
			sc := Bootstrap{Tenant: owner, System: map[string]any{"workflow_execution_id": "run", "query": query, "optional": nil}, Inputs: map[string]any{"question": query, "sys.query": "input"}, Aliases: []string{"start", "s", "start"}, Environment: bootstrapEnv, Conversation: `{"list":{"id":"cid","name":"saved","value_type":"array[number]","value":[],"selector":["env","token"]}}`}
			pool, err := NewRunPool(t.Context(), p, sc, decrypt)
			if err != nil {
				t.Error(err)
				return
			}
			check := func(path string, k engine.Kind, want string) {
				v, err := pool.Require(strings.Split(path, "."), k)
				if err != nil || v.Text() != want {
					t.Error(path, err)
				}
			}
			check("sys.query", engine.String, query)
			check("sys.workflow_run_id", engine.String, "run")
			check("sys.files", engine.ArrayAny, "")
			check("env.token", engine.Secret, owner+" plaintext")
			check("env.n", engine.Integer, "0")
			check("env.s", engine.String, "")
			check("env.model.name", engine.String, "chat")
			check("conversation.saved", engine.ArrayNumber, "")
			check("s.question", engine.String, query)
			check("start.question", engine.String, query)
			if v, ok := pool.Variable(engine.Selector{"env", "token"}); !ok || v.ID != "env-id" || !v.Value.Sensitive() {
				t.Error("lost metadata")
			}
			if _, ok := pool.Get(engine.Selector{"sys", "optional"}); ok {
				t.Error("nil system value")
			}
		})
	}
	wg.Wait()
	if calls.Load() != 24 {
		t.Fatal("unexpected decryption count")
	}
	fail := func(b Bootstrap) {
		t.Helper()
		if got, err := NewRunPool(t.Context(), p, b, decrypt); !errors.Is(err, ErrVariables) || got != nil {
			t.Fatal("accepted malformed variables", err)
		}
	}
	for _, stored := range []string{"[]", "null", bootstrapEnv + "{}", strings.Replace(bootstrapEnv, `"value":0`, `"value":false`, 1), strings.Replace(bootstrapEnv, `"provider":"demo"`, `"provider":""`, 1), strings.Replace(bootstrapEnv, `"name":"s"`, `"name":"token"`, 1)} {
		fail(Bootstrap{Tenant: "t", Environment: stored})
	}
	fail(Bootstrap{Tenant: "t", Environment: bootstrapEnv, Aliases: []string{"sys"}})
	fail(Bootstrap{Tenant: "t", Environment: bootstrapEnv, MaxVariableSize: 2})
	fail(Bootstrap{Tenant: "t", Environment: bootstrapEnv, Conversation: `{"v":{"name":"v","value_type":"boolean","value":1}}`})
	if calls.Load() != 24 {
		t.Fatal("decrypted before validation")
	}
	anonymous, err := NewRunPool(t.Context(), p, Bootstrap{System: map[string]any{"workflow_run_id": "current", "workflow_execution_id": "old"}, Environment: bootstrapEnv}, nil)
	if err != nil || len(anonymous.ByPrefix("env")) != 0 || anonymous.ByPrefix("sys")["workflow_run_id"] != "current" {
		t.Fatal("tenant-free initialization", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewRunPool(ctx, p, Bootstrap{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
