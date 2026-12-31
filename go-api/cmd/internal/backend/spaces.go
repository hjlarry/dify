package backend

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func spaceOrigin(raw string, allowHTTP bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.EscapedPath() != "" && u.EscapedPath() != "/" {
		return "", errors.New("invalid KNOWLEDGE_FS_BASE_URL origin")
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	ip, _ := netip.ParseAddr(host)
	plainHTTP := u.Scheme == "http" && (allowHTTP || ip.IsLoopback() || strings.EqualFold(host, "localhost"))
	if u.Scheme != "https" && !plainHTTP {
		return "", errors.New("KNOWLEDGE_FS_BASE_URL requires HTTPS")
	}
	return u.Scheme + "://" + u.Host, nil
}

func (b *Backend) openSpaces(cfg config.Config, mux *http.ServeMux) error {
	ready := cfg.SpaceLifecycle.Ready(cfg.SpaceCapabilities)
	if !cfg.KnowledgeFS && !ready {
		return nil
	}
	if !cfg.SpaceCapabilities {
		return errors.New("KnowledgeFS requires capability v2")
	}
	base, err := spaceOrigin(os.Getenv("KNOWLEDGE_FS_BASE_URL"), cfg.SpaceInsecureHTTP)
	if err != nil {
		return err
	}
	option := func(name, def string) string { return cmp.Or(strings.TrimSpace(os.Getenv("KNOWLEDGE_FS_"+name)), def) }
	const capPrefix = "CAPABILITY_V2_"
	ttl, e1 := strconv.Atoi(option(capPrefix+"MAX_TTL_SECONDS", "60"))
	maxAge, e2 := strconv.Atoi(option("JWKS_CACHE_MAX_AGE_SECONDS", "300"))
	timeout, e3 := strconv.ParseFloat(option("RETRIEVAL_TEST_TIMEOUT_SECONDS", "75"), 64)
	productTimeout, e4 := strconv.ParseFloat(option("TIMEOUT_SECONDS", "10"), 64)
	productLimit, e5 := strconv.ParseInt(option("PRODUCT_MAX_RESPONSE_BYTES", "4194304"), 10, 64)
	if e5 != nil || productLimit <= 0 || productLimit > 16<<20 || e1 != nil || e2 != nil || e3 != nil || e4 != nil || !(productTimeout > 0 && productTimeout <= 60) || ttl < 1 || ttl > 60 || maxAge < 1 || maxAge > 86400 || !(timeout > 60 && timeout <= 120) {
		return errors.New("invalid KnowledgeFS TTL, cache age or timeout")
	}
	signer, err := crypto.NewRS256Signer(option(capPrefix+"SIGNING_KID", ""), []byte(option(capPrefix+"PRIVATE_KEY_PEM", "")), option(capPrefix+"PREVIOUS_PUBLIC_JWKS", ""))
	if err != nil {
		return err
	}
	gate := &usecase.SpaceGate{Store: b.Knowledge.Store}
	issuer := usecase.SpaceIssuer{Gate: gate, Store: b.Knowledge.Store, Key: signer, Issuer: option(capPrefix+"ISSUER", "dify-control-plane"), Audience: option(capPrefix+"AUDIENCE", "knowledge-fs"), TTL: ttl,
		Preview: func(ctx context.Context, a domain.SpaceAccess, query bool) (bool, error) {
			if len(a.Batch) > 0 {
				allowed, err := b.Console.Auth.Enterprise.KnowledgeSpaceBatch(ctx, a.Tenant, a.User, a.Batch, query)
				if err != nil {
					return false, err
				}
				for _, id := range a.Batch {
					if !allowed[id] {
						return false, nil
					}
				}
				return true, nil
			}
			return b.Console.Auth.Enterprise.KnowledgeSpaceAccess(ctx, a.Tenant, a.User, a.Control, query)
		}}
	gateway, err := usecase.NewSpaceGateway(base, issuer.Issue, b.Knowledge.Files.AgentQueryImage)
	if err != nil {
		return err
	}
	issue := func(ctx context.Context, c domain.Caller, id string) (domain.RetrievalCapability, error) {
		grant, err := issuer.Issue(ctx, domain.SpaceAccess{SpacePrincipal: domain.SpacePrincipal{Caller: c, Channel: "workflow"}, Control: id, Operation: "retrieveEvidence"})
		if err != nil {
			return domain.RetrievalCapability{}, err
		}
		return domain.RetrievalCapability{Tenant: grant.Tenant, App: grant.App, ControlSpace: grant.Control, Space: grant.Space, Trace: grant.Trace, Token: grant.Token}, nil
	}
	client, err := adapter.NewSpaceClient(base, time.Duration(timeout*float64(time.Second)), 4<<20, issue)
	if err != nil {
		return err
	}
	client.ProductLimit = productLimit
	client.ProductTimeout = time.Duration(productTimeout * float64(time.Second))
	remote := &adapter.LifecycleClient{Client: client, Issue: issuer.IssueLifecycle, Timeout: client.ProductTimeout}
	b.closeSpace = client.Close
	if ready {
		if err := cfg.SpaceLifecycle.Validate(); err != nil {
			return err
		}
		b.Lifecycle = &usecase.SpaceLifecycle{Store: b.Knowledge.Store, Remote: remote, Enabled: cfg.KnowledgeFS, Batch: cfg.SpaceLifecycle.Batch, LeaseSeconds: cfg.SpaceLifecycle.LeaseSeconds}
	}
	if cfg.KnowledgeFS {
		gate.Remote = remote
		b.Knowledge.SpaceGate = gate
		b.Knowledge.Spaces = gateway
		b.Knowledge.SendInvestigation = client.CaptureInvestigation
		b.Knowledge.SendMiss = client.CaptureRetrievalMiss
		b.Knowledge.ReadKnowledge = client.ReadKnowledge
		b.Knowledge.ReadFiles = client.ReadFiles
		b.Knowledge.ProductJSON = client.ProductJSON
		b.Knowledge.ProductStream = client.ProductStream
		b.Workflows.Runtime.Retrieval.Space = client.Retrieve
		b.Workflows.Runtime.Retrieval.Capture = b.Knowledge.QueueMiss
	}
	if cfg.SpaceBackground.Enabled {
		if err := cfg.SpaceBackground.Validate(); err != nil {
			return err
		}
		b.SpaceJobs = &repo.SpaceJobs{Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix, Cloud: cfg.Edition == "CLOUD", Timeout: cfg.SpaceBackground.Timeout}
	}
	if mux != nil {
		callbacks := transport.API{Service: b.Knowledge, Remote: adapter.NewRemoteFiles(),
			BindingKey: domain.NewSpaceBindingKey(os.Getenv("VECTOR_STORE"), os.Getenv("KNOWLEDGE_TIDB_BINDING_KEY"))}
		if b.SpaceJobs != nil {
			callbacks.Background = b.SpaceJobs
		}
		callbacks.RegisterSpaceCallbacks(mux, cfg.PluginInnerKey)
		data, err := json.Marshal(map[string]any{"keys": signer.PublicKeys()})
		if err != nil {
			return err
		}
		mux.HandleFunc("GET /console/api/knowledge-fs/.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d, must-revalidate", maxAge))
			_, _ = w.Write(data)
		})
	}
	return nil
}
