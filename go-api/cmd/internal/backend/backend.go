// Package backend wires the same tenant, provider and storage dependencies
// for the HTTP API and the background worker.
package backend

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/adapter"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	apprepo "github.com/langgenius/dify/go-api/internal/app/repo"
	app "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/identity"
	auth "github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	knowledgestore "github.com/langgenius/dify/go-api/internal/knowledge/repo"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/document"
	"github.com/langgenius/dify/go-api/internal/platform/mailer"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/provider"
	plugins "github.com/langgenius/dify/go-api/internal/provider/adapter"
	models "github.com/langgenius/dify/go-api/internal/provider/usecase"
	skilldomain "github.com/langgenius/dify/go-api/internal/skill/domain"
	skillrepo "github.com/langgenius/dify/go-api/internal/skill/repo"
	"github.com/langgenius/dify/go-api/internal/workflow"
	runtime "github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/migrations"
)

type Backend struct {
	Events     *telemetry.Enterprise
	Telemetry  *telemetry.Provider
	Storage    *db.Connections
	Console    auth.Console
	Tokens     auth.ServiceAuth
	Providers  *models.Service
	Daemon     *plugins.Client
	Apps       *app.Service
	Skills     *skillrepo.Store
	Knowledge  *datasets.Service
	SpaceJobs  *knowledgestore.SpaceJobs
	Lifecycle  *datasets.SpaceLifecycle
	Objects    blob.Store
	Documents  document.Extractor
	Workflows  *workflow.Service
	Chats      *conversation.Service
	sandbox    *runtime.Sandbox
	closeAgent func()
	closeSpace func()
}

// Open registers handlers only for an API process with an HTTP mux.
func Open(ctx context.Context, cfg config.Config, mux *http.ServeMux) (*Backend, error) {
	saas, enterprise, err := httpclient.New(cfg)
	if err != nil {
		return nil, err
	}
	b := &Backend{}
	b.Storage, err = db.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// An API without storage serves the stateless bootstrap endpoints only.
	// Configured services must never adopt work on a partial or newer schema.
	if b.Storage.PG != nil {
		check, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := migrations.Apply(check, b.Storage.PG, migrations.ForDeployment(migrations.Check, cfg.EngineRouteKey != ""))
		cancel()
		if err != nil {
			b.Storage.Close()
			return nil, err
		}
	}
	err = b.Storage.OpenStorage(ctx, cfg)
	if err != nil {
		b.Close()
		return nil, err
	}
	b.Objects = b.Storage.Objects
	b.Console, b.Tokens = identity.Register(mux, cfg, b.Storage, saas, enterprise)
	b.Providers, b.Daemon, err = provider.Register(mux, b.Storage, b.Console.Auth, b.Console.Required)
	if err != nil {
		b.Close()
		return nil, err
	}
	b.Providers.PreviewAPI = runtime.PreviewAPI
	clients := runtime.ToolProviders{Vault: b.Providers.Vault}
	b.Providers.DiscoverMCP = clients.DiscoverMCP
	b.Providers.CheckMCP = clients.CheckMCP
	b.Documents, err = document.NewExtractor(os.Getenv("UNSTRUCTURED_API_URL"), os.Getenv("UNSTRUCTURED_API_KEY"), 0)
	if err != nil {
		b.Close()
		return nil, err
	}
	b.Events = telemetry.NewEnterprise(ctx, cfg.Edition, cfg.RedisPrefix, b.Storage.Redis, b.Objects, mux == nil, slog.Default())
	appStore := &apprepo.Store{Events: b.Events, Cloud: cfg.Edition == "CLOUD", Objects: b.Objects, Pool: b.Storage.PG, Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix, StoragePath: cfg.StoragePath, KeyVault: b.Storage.Vault}
	if b.Events != nil {
		b.Events.ReadWorkflow = appStore.EnterpriseWorkflow
		b.Events.ReadMessage = appStore.EnterpriseMessage
		b.Events.ReadNames = appStore.EnterpriseNames
		b.Events.ReadEmbeddings = appStore.EnterpriseEmbeddings
	}
	b.Apps = &app.Service{Auth: b.Console.Auth, Plugins: b.Providers, Personal: b.Providers, Resources: b.Providers, AgentTools: b.Providers, WorkflowTools: b.Providers, Classic: b.Providers, Vault: b.Providers.Vault, TraceVerifier: adapter.NewTraceVerifier(), Remote: adapter.NewRemote(), Apps: appStore}
	b.Apps.ExternalExporter = adapter.NewTraceExporter()
	b.Apps.ExternalGateway = adapter.NewExternalGateway(cfg.ExternalAgents.Limits)
	b.Providers.GuestOAuthRoute = b.Apps.Apps.GuestOAuthRoute
	if cfg.Edition == "CLOUD" {
		archive, archiveErr := blob.OpenArchive(ctx, os.Getenv("ARCHIVE_STORAGE_EXPORT_BUCKET"))
		if archiveErr != nil {
			slog.Warn("log export archive storage unavailable")
		} else {
			b.Apps.ExportStorage = archive
		}
		bundles, err := blob.OpenArchive(ctx, os.Getenv("ARCHIVE_STORAGE_ARCHIVE_BUCKET"))
		if err != nil && os.Getenv("ARCHIVE_STORAGE_ARCHIVE_BUCKET") != "" {
			slog.Warn("workflow archive storage unavailable")
		}
		b.Apps.Archives = adapter.ArchiveFiles{Bundles: bundles, Exports: b.Apps.ExportStorage}
	} else {
		b.Apps.ExportStorage = b.Objects
	}
	if mux != nil {
		b.Apps.Templates = adapter.NewTemplates(cfg.ConsoleWebURL)
	}
	b.Knowledge = knowledge.Register(mux, b.Storage, b.Console.Auth, b.Console.Required, knowledge.Dependencies{
		ExternalPreview: b.Apps.ExternalPreview,
		RankClient:      b.Daemon, SourcePlugins: b.Daemon, Generator: b.Daemon, Online: b.Daemon, Vault: b.Providers.Vault, TokenCounter: b.Daemon, Embedding: b.Daemon,
		Models: b.Providers, Tags: b.Apps.Apps, Objects: b.Objects, Extractor: b.Documents,
	})
	limits := skilldomain.Limits{Entries: cfg.SkillMaxEntries, Bytes: cfg.SkillMaxBytes, Readme: cfg.SkillMaxReadme, Archive: int64(b.Knowledge.Files.Limits.Skill) << 20}
	b.Apps.Creators = adapter.NewCreators(cfg.CreatorsURL)
	b.Apps.PackageStorage = b.Objects
	b.Apps.ExternalFiles = b.Knowledge.Files
	b.Apps.PackageUploads = b.Knowledge.Files.Limits
	b.Apps.PackageLimits = dsl.AgentLimits{Tools: cfg.AgentPackageTools, Bytes: cfg.AgentPackageBytes, Document: cfg.AgentManifestBytes, Entries: cfg.AgentPackageEntries, Image: int64(b.Knowledge.Files.Limits.Image) << 20, Skill: limits}
	b.Skills = &skillrepo.Store{Pool: b.Storage.PG, Objects: b.Objects, Limits: limits}
	if err = b.openWorkflow(cfg); err != nil {
		b.Close()
		return nil, err
	}
	sender, err := mailer.Configured()
	if err != nil {
		b.Close()
		return nil, err
	}
	if sender != nil {
		b.Console.Auth.Mail = sender
		b.Console.Auth.InnerMail = sender
		if b.sandbox != nil {
			b.Console.Auth.RenderMail = b.sandbox.RenderImmutable
		}
		b.Workflows.Forms.Mail = sender
	}
	if err = b.openSpaces(cfg, mux); err != nil {
		b.Close()
		return nil, err
	}
	serviceName := "dify-api"
	if mux == nil {
		serviceName = "dify-worker"
	}
	otelCfg := telemetry.FromEnv(serviceName)
	otelCfg.RetryQueue = db.DeliveryQueue{Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix + "go:trace_exports", ScheduleTTL: 24 * time.Hour}
	b.Telemetry, err = telemetry.New(ctx, otelCfg, b.Apps.TraceResolver(b.Providers.Vault))
	if err != nil {
		slog.Warn("OTLP tracing disabled", "reason", err)
	}
	b.Workflows.Personal = b.Apps
	b.Workflows.Runtime.Native.External = b.Apps.RunExternalNode
	b.Workflows.ExternalCalls = b.Apps
	b.Workflows.ExternalCallTotals = appStore.ExternalCallTotals
	b.Apps.ExternalCallGrant = b.Workflows.ExternalCallGrant
	b.Apps.ExternalDebug = b.Workflows.Runs.FinishExternalDebug
	b.Workflows.Telemetry = b.Telemetry
	b.Workflows.Enterprise = b.Events
	b.Chats = conversation.New(b.Storage.PG, b.Workflows)
	b.Chats.Store.Events = b.Events
	b.Chats.ConfigSkills = b.Skills
	b.Chats.Jobs.Cache, b.Chats.Jobs.Prefix = b.Storage.Redis, cfg.RedisPrefix
	b.Chats.Jobs.TTL = time.Duration(positive("RUN_JOB_TTL_SECONDS", 86400)) * time.Second
	return b, nil
}

func (b *Backend) Close() {
	if b.Chats != nil {
		b.Chats.Close()
	}
	if b.sandbox != nil {
		b.sandbox.Close()
	}
	if b.closeAgent != nil {
		b.closeAgent()
	}
	if b.closeSpace != nil {
		b.closeSpace()
	}
	if b.Knowledge != nil {
		b.Knowledge.Close()
	}
	if b.Daemon != nil {
		b.Daemon.Close()
	}
	b.Events.Close()
	b.Telemetry.Close()
	b.Storage.Close()
}
