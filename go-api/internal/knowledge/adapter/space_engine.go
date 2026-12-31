package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// This is the external executor's wire protocol name. Go owns the queue and
// only passes an operation or validated locator to the existing Node bundle.
const spaceIPC = "knowledge-fs-celery-v1"

var errExecutor = errors.New("KnowledgeFS executor did not acknowledge the request")

func spaceEnvironment(source []string) []string {
	var backend string
	for _, pair := range source {
		if v, ok := strings.CutPrefix(pair, "VECTOR_STORE="); ok {
			backend = strings.TrimSpace(v)
		}
	}
	options := map[string][]string{
		"qdrant":         {"QDRANT_URL", "QDRANT_API_KEY"},
		"weaviate":       {"WEAVIATE_ENDPOINT", "WEAVIATE_API_KEY"},
		"tidb_on_qdrant": {"KNOWLEDGE_TIDB_BINDING_KEY", "KNOWLEDGE_TIDB_REDIS_URL", "KNOWLEDGE_TIDB_REDIS_PREFIX"},
		"pgvector":       {"PGVECTOR_HOST", "PGVECTOR_PORT", "PGVECTOR_USER", "PGVECTOR_PASSWORD", "PGVECTOR_DATABASE", "PGVECTOR_MAX_CONNECTION", "PGVECTOR_PG_BIGM", "PGVECTOR_SSLMODE"},
		"elasticsearch":  {"ELASTICSEARCH_HOST", "ELASTICSEARCH_PORT", "ELASTICSEARCH_USERNAME", "ELASTICSEARCH_PASSWORD", "ELASTICSEARCH_USE_CLOUD", "ELASTICSEARCH_CLOUD_URL", "ELASTICSEARCH_API_KEY"},
	}
	prefixes := []string{"KNOWLEDGE_", "UNSTRUCTURED_", "RESEARCH_TASK_", "DURABLE_DELETION_", "DIFY_ROOT_", "DIFY_MODEL_RUNTIME_", "DIFY_DATASOURCE_RUNTIME_"}
	var env []string
	for _, pair := range source {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || strings.Contains(key, "PRIVATE_KEY") {
			continue
		}
		switch key {
		case "KNOWLEDGE_BACKGROUND_EXECUTION", "DIFY_ROOT_KNOWLEDGE_BACKGROUND_EXECUTION_OVERRIDE":
			continue
		case "KNOWLEDGE_FS_BACKGROUND_DATABASE_URL":
			// DATABASE_URL in the Go process belongs to Dify, not the external service.
			env = append(env, "DATABASE_URL="+value)
		case "VECTOR_STORE", "PATH", "LANG", "LC_ALL", "TMPDIR", "POSTGRES_CONNECTION_TIMEOUT_MS", "POSTGRES_IDLE_TIMEOUT_MS", "POSTGRES_POOL_MAX", "DEPLOYMENT_EDITION", "BILLING_API_URL", "BILLING_API_SECRET_KEY", "DIFY_INNER_API_URL", "DIFY_INNER_API_KEY", "DIFY_OBJECT_STORAGE_REQUEST_TIMEOUT_MS", "DIFY_REMOTE_IMAGE_REQUEST_TIMEOUT_MS":
			env = append(env, pair)
		default:
			if slices.Contains(options[backend], key) || !strings.HasPrefix(key, "KNOWLEDGE_TIDB_") && slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(key, p) }) {
				env = append(env, pair)
			}
		}
	}
	return append(env, "KNOWLEDGE_BACKGROUND_EXECUTION=celery", "DIFY_ROOT_KNOWLEDGE_BACKGROUND_EXECUTION_OVERRIDE=celery", "NODE_ENV=production")
}

// Each queue has one private process. The bundle permits one outstanding
// request and reloads task scope using the external database connection.
type SpaceEngine struct {
	mu      sync.Mutex
	command func() *exec.Cmd
	process *exec.Cmd
	input   io.WriteCloser
	output  *bufio.Reader
}

// NewSpaceEngine ties the shared process to the lifetime of the queue.
// Cancellation of an individual delivery is handled in Execute.
func NewSpaceEngine(ctx context.Context, path string) (*SpaceEngine, error) {
	info, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() {
		return nil, errors.New("missing KnowledgeFS executor bundle")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, errors.New("node is required for KnowledgeFS background work")
	}
	env := spaceEnvironment(os.Environ())
	return &SpaceEngine{command: func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, node, path)
		cmd.Dir = filepath.Dir(path)
		cmd.Env = env
		return cmd
	}}, nil
}

func (e *SpaceEngine) start() error {
	if e.process != nil {
		return nil
	}
	cmd := e.command()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return err
	}
	e.process, e.input, e.output = cmd, in, bufio.NewReaderSize(out, domain.SpaceFrameBytes)
	return nil
}

func (e *SpaceEngine) stop() {
	if e.process == nil {
		return
	}
	_ = syscall.Kill(-e.process.Process.Pid, syscall.SIGKILL)
	_ = e.input.Close()
	_ = e.process.Wait()
	e.process = nil
	e.input = nil
	e.output = nil
}

func (e *SpaceEngine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stop()
}

func (e *SpaceEngine) Execute(ctx context.Context, operation string, delivery *domain.SpaceDelivery) (domain.SpaceOutcome, error) {
	var empty domain.SpaceOutcome
	id := uuid.NewString()
	req := domain.Object{"protocol": spaceIPC, "id": id, "operation": operation}
	if delivery != nil {
		if operation != "delivery" || !delivery.Valid() {
			return empty, domain.ErrSpaceLocator
		}
		req["delivery"] = delivery
	} else if domain.SpaceOperations()[operation] == "" {
		return empty, domain.ErrSpaceLocator
	}
	frame, err := json.Marshal(req)
	if err != nil || len(frame)+1 > domain.SpaceFrameBytes {
		return empty, domain.ErrSpaceLocator
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := e.start(); err != nil {
		return empty, errExecutor
	}

	// Killing the private process group releases blocked reads and writes and
	// also terminates native parser children. Wait for the signal before reaping.
	pid := e.process.Process.Pid
	killed := make(chan struct{})
	stopTimeout := context.AfterFunc(ctx, func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		close(killed)
	})
	_, err = e.input.Write(append(frame, '\n'))
	var line []byte
	if err == nil {
		line, err = e.output.ReadSlice('\n')
	}
	if !stopTimeout() {
		<-killed
		e.stop()
		return empty, ctx.Err()
	}
	var reply struct {
		Protocol, ID string
		OK           bool
		Result       domain.SpaceOutcome
	}
	if err != nil || e.output.Buffered() != 0 || json.Unmarshal(line, &reply) != nil || reply.Protocol != spaceIPC || reply.ID != id || !reply.OK || !reply.Result.Valid(delivery != nil) {
		e.stop()
		return empty, errExecutor
	}
	return reply.Result, nil
}
