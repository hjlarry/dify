package backend

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
	search "github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func positive(key string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil && n > 0 {
		return n
	}
	return fallback
}
func seconds(key string, fallback time.Duration) time.Duration {
	if n, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil && n > 0 && n < 1<<33 {
		return time.Duration(n * float64(time.Second))
	}
	return fallback
}

func (b *Backend) openWorkflow(cfg config.Config) error {
	var err error
	runs := repo.Runs{Pool: b.Storage.PG, DefaultLimit: positive("APP_DEFAULT_ACTIVE_REQUESTS", 0)}
	limits := nodes.DefaultCodeLimits()
	limits.MaxNumber = int64(positive("CODE_MAX_NUMBER", int(limits.MaxNumber)))
	if n, err := strconv.ParseInt(os.Getenv("CODE_MIN_NUMBER"), 10, 64); err == nil && n < 0 {
		limits.MinNumber = n
	}
	limits.Depth = positive("CODE_MAX_DEPTH", limits.Depth)
	limits.Precision = positive("CODE_MAX_PRECISION", limits.Precision)
	limits.StringLength = positive("CODE_MAX_STRING_LENGTH", limits.StringLength)
	limits.StringArray = positive("CODE_MAX_STRING_ARRAY_LENGTH", limits.StringArray)
	limits.NumberArray = positive("CODE_MAX_NUMBER_ARRAY_LENGTH", limits.NumberArray)
	limits.ObjectArray = positive("CODE_MAX_OBJECT_ARRAY_LENGTH", limits.ObjectArray)
	httpNode := config.HTTPRequestNode()
	rt := nodes.Runtime{Documents: b.Documents, CodeLimits: limits, TemplateLimit: positive("TEMPLATE_TRANSFORM_MAX_LENGTH", 400000),
		Tools: nodes.ToolRuntime{Depth: positive("WORKFLOW_CALL_MAX_DEPTH", 5)},
		HTTP: nodes.HTTPOptions{Timeouts: outbound.Timeouts{Connect: time.Duration(httpNode.Connect) * time.Second, Read: time.Duration(httpNode.Read) * time.Second, Write: time.Duration(httpNode.Write) * time.Second},
			MaxBinarySize: int64(positive("HTTP_REQUEST_NODE_MAX_BINARY_SIZE", 10<<20)), MaxTextSize: int64(positive("HTTP_REQUEST_NODE_MAX_TEXT_SIZE", 1<<20))},
		Retrieval: nodes.RetrievalRuntime{Rerank: search.Reranker{Resolver: b.Providers, Client: b.Daemon}.Rank},
	}
	if cfg.SandboxURL != "" {
		b.sandbox, err = adapter.NewSandbox(cfg.SandboxURL, cfg.SandboxAPIKey, seconds("CODE_EXECUTION_READ_TIMEOUT", 60*time.Second))
		if err != nil {
			return err
		}
		rt.Sandbox = b.sandbox
	}
	b.Workflows = &workflow.Service{Metering: metering.Scope{Enabled: cfg.AgentMeteringEnabled, Project: cfg.AgentMeteringProject, Start: cfg.AgentMeteringStart},
		BuilderWorkers: positive("WORKFLOW_GENERATOR_NODE_BUILDER_MAX_WORKERS", usecase.DefaultBuilderWorkers),
		ToolSandbox:    b.sandbox, AgentShellEnabled: cfg.AgentShellEnabled, Runs: runs, Providers: b.Providers, Client: b.Daemon, Knowledge: b.Knowledge, Runtime: rt,
		ModerationLimits: moderation.Limits{Buffer: positive("MODERATION_BUFFER_SIZE", 300), Segment: positive("MODERATION_NON_STREAM_SEGMENT_SIZE", 2000)},
		Admission:        usecase.Admission{Store: runs, Cloud: cfg.BillingEnabled, SaaS: b.Console.Auth.SaaS, MaxActive: positive("APP_MAX_ACTIVE_REQUESTS", 0)},
		Cache:            engine.NewCache(workflow.Compiler(), 128), MaxSteps: positive("WORKFLOW_MAX_EXECUTION_STEPS", 500), MaxVariableSize: positive("MAX_VARIABLE_SIZE", 200*1024),
		MaxTime: seconds("WORKFLOW_MAX_EXECUTION_TIME", time.Hour), Parallelism: positive("GRAPH_ENGINE_MAX_WORKERS", 10)}
	if url := os.Getenv("AGENT_BACKEND_BASE_URL"); url != "" {
		b.Workflows.CallLimits, err = agentCallLimits()
		if err != nil {
			return err
		}
		reconnects, parseErr := strconv.Atoi(os.Getenv("AGENT_BACKEND_STREAM_MAX_RECONNECTS"))
		if parseErr != nil || reconnects < 0 {
			reconnects = 3
		}
		b.closeAgent, err = b.Workflows.ConnectAgent(url, os.Getenv("AGENT_BACKEND_API_TOKEN"), seconds("AGENT_BACKEND_STREAM_READ_TIMEOUT_SECONDS", 30*time.Second), seconds("AGENT_BACKEND_BINDING_FILE_DOWNLOAD_TIMEOUT_SECONDS", 240*time.Second), reconnects)
		if err != nil {
			return err
		}
	}
	b.Apps.AgentHomes = b.Workflows.AgentResources
	b.Workflows.Runtime.Native.Skills = b.Skills
	if cfg.Console.Trace {
		b.Workflows.Admission.Tracing = b.Apps
	}
	forms := &usecase.Forms{Store: runs, Objects: b.Objects, Vault: b.Providers.Vault, WebURL: cfg.AppWebURL, Global: seconds("HUMAN_INPUT_GLOBAL_TIMEOUT_SECONDS", 7*24*time.Hour)}
	b.Workflows.Forms = forms
	return nil
}

func agentCallLimits() (usecase.CallLimits, error) {
	l := usecase.DefaultCallLimits()
	l.Primary = positive("AGENT_CALL_CONCURRENT_LIMIT", l.Primary)
	l.Timeout = seconds("AGENT_CALL_EXECUTION_TIMEOUT_SECONDS", l.Timeout)
	l.Lease = seconds("AGENT_CALL_DISPATCH_LEASE_SECONDS", l.Lease)
	l.Retry = seconds("AGENT_CALL_RECOVERY_INTERVAL_SECONDS", l.Retry)
	if l.Timeout < time.Millisecond || l.Lease < time.Millisecond || l.Retry < time.Millisecond {
		return l, errors.New("invalid Agent Call timing")
	}
	if raw := os.Getenv("AGENT_CALL_SAAS_CONCURRENT_LIMITS"); raw != "" {
		var plans map[string]int
		if json.Unmarshal([]byte(raw), &plans) != nil || plans == nil {
			return l, errors.New("invalid AGENT_CALL_SAAS_CONCURRENT_LIMITS")
		}
		for _, n := range plans {
			if n <= 0 {
				return l, errors.New("AGENT_CALL_SAAS_CONCURRENT_LIMITS must be positive")
			}
		}
		l.Plans = plans
	}
	return l, nil
}
