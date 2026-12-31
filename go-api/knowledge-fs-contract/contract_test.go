package contract_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

const (
	openapi    = "knowledge-fs.openapi.json"
	operations = "dify-capability-v2-operations.json"
	profile    = "dify-capability-v2-auth-profile.json"
	vector     = "dify-capability-v2-test-vector.json"
	source     = "source-provenance.json"
	products   = "../knowledge-fs-product-operations.json"
	gaps       = "../knowledge-fs-product-operation-gaps.json"
	lockFile   = "../knowledge-fs-contract.lock.json"
)

type artifacts string

func (pin artifacts) read(t *testing.T, path string) []byte {
	t.Helper()
	if filepath.Base(path) == path {
		path = filepath.Join(string(pin), path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (pin artifacts) load(t *testing.T, path string, to any) {
	t.Helper()
	if err := json.Unmarshal(pin.read(t, path), to); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func (pin artifacts) digest(t *testing.T, path string) string {
	total := sha256.Sum256(pin.read(t, path))
	return hex.EncodeToString(total[:])
}

type provenance struct {
	SchemaVersion int    `json:"schemaVersion"`
	Repository    string `json:"repository"`
	Commit        string `json:"commit"`
	Tree          string `json:"tree"`
}

type lock struct {
	SchemaVersion    int    `json:"schemaVersion"`
	SourceCommit     string `json:"sourceCommit"`
	SourceTree       string `json:"sourceTree"`
	SourceProvenance string `json:"sourceProvenanceSha256"`
	OpenAPI          string `json:"openapiSha256"`
	Policy           string `json:"capabilityPolicySha256"`
	Auth             string `json:"capabilityV2AuthManifestSha256"`
	Vector           string `json:"capabilityV2AuthTestVectorSha256"`
	Manifest         string `json:"productOperationManifestSha256"`
	Gaps             string `json:"productOperationGapManifestSha256"`
}

func (pin artifacts) currentLock(t *testing.T) lock {
	var p provenance
	pin.load(t, source, &p)
	if p.SchemaVersion != 1 || p.Repository != "https://github.com/langgenius/knowledge-fs" {
		t.Fatal("invalid KnowledgeFS provenance")
	}
	for _, id := range []string{p.Commit, p.Tree} {
		if _, err := hex.DecodeString(id); err != nil || len(id) != 40 {
			t.Fatal("invalid KnowledgeFS git object")
		}
	}
	return lock{6, p.Commit, p.Tree, pin.digest(t, source), pin.digest(t, openapi), pin.digest(t, operations), pin.digest(t, profile), pin.digest(t, vector), pin.digest(t, products), pin.digest(t, gaps)}
}

type capability struct {
	OperationID, Method, Path, Action, ResourceType string
	AllowedCallerKinds                              []string
}

type product struct {
	ProductOperationID, KFSOperationID, Method, Path, Action, Resource, Transport string
	Limits                                                                        struct{ ProductMaxRequestBytes, ProductMaxResponseBytes, KFSMaxResponseBytes int64 }
}

func TestKnowledgeFSContract(t *testing.T) {
	pin := artifacts(".")
	if *refreshFrom != "" {
		pin = exportPin(t, *refreshFrom)
	}
	got := pin.currentLock(t)
	if *refreshFrom == "" {
		var want lock
		pin.load(t, lockFile, &want)
		if got != want {
			t.Fatalf("KnowledgeFS contract drift\nfiles %+v\nlock  %+v", got, want)
		}
	}
	var policy struct {
		SchemaVersion int
		Operations    []capability
	}
	pin.load(t, operations, &policy)
	byID := map[string]capability{}
	for _, op := range policy.Operations {
		if op.OperationID == "" || byID[op.OperationID].OperationID != "" {
			t.Fatalf("empty or duplicate operation %q", op.OperationID)
		}
		byID[op.OperationID] = op
	}
	if policy.SchemaVersion != 1 || len(byID) != 139 {
		t.Fatalf("unexpected Capability v2 policy: %d operations", len(byID))
	}
	pin.checkProducts(t, byID)
	pin.checkControlPlane(t, byID)
	pin.checkSignature(t, byID)
	if *refreshFrom != "" && !t.Failed() {
		for _, name := range []string{openapi, operations, profile, vector, source} {
			save(t, name, pin.read(t, name))
		}
		saveJSON(t, lockFile, got)
	}
}

func (pin artifacts) checkProducts(t *testing.T, policy map[string]capability) {
	var api struct {
		Paths map[string]map[string]struct {
			OperationID string
			MaxResponse int64 `json:"x-knowledge-fs-max-response-bytes"`
		}
	}
	var catalog struct {
		SchemaVersion int
		Operations    []product
	}
	pin.load(t, openapi, &api)
	pin.load(t, products, &catalog)
	var registry map[string]domain.ProductOperation
	pin.load(t, "../internal/knowledge/domain/space_operations.json", &registry)
	if catalog.SchemaVersion != 2 || len(catalog.Operations) != 132 || len(registry) != 131 {
		t.Fatal("review the KnowledgeFS product operation inventory")
	}
	seen := map[string]bool{}
	for _, p := range catalog.Operations {
		name := p.ProductOperationID
		op := policy[p.KFSOperationID]
		spec := api.Paths[p.Path][strings.ToLower(p.Method)]
		if seen[name] || name == "" || op.OperationID == "" || op.Method != p.Method || op.Path != p.Path || op.ResourceType != p.Resource || op.Action != p.Action ||
			spec.OperationID != op.OperationID || spec.MaxResponse != p.Limits.KFSMaxResponseBytes {
			t.Errorf("product manifest, policy and OpenAPI disagree for %s", name)
			continue
		}
		seen[name] = true
		got, ok := domain.ProductSpec(name)
		if name == domain.WorkflowMissOperation {
			// A durable workflow job sends this report. It has no direct product caller.
			id := uuid.NewString()
			job := domain.MissJob{Tenant: id, Control: id, App: id, User: id, Role: "end-user"}
			action, err := job.Access().Policy()
			if ok || err != nil || action.Operation != op.OperationID || action.Action != op.Action || !slices.Equal(op.AllowedCallerKinds, []string{"workflow"}) ||
				p.Limits.ProductMaxRequestBytes != 128<<10 || p.Limits.ProductMaxResponseBytes != 64<<10 {
				t.Errorf("workflow report policy drift: %s", name)
			}
			continue
		}
		var callers []string
		for _, kind := range []string{"interactive", "service"} {
			if slices.Contains(op.AllowedCallerKinds, kind) {
				callers = append(callers, kind)
			}
		}
		if !ok || got.Permission == "" || got.Method != p.Method || got.Path != p.Path || got.Operation != op.OperationID ||
			got.Action != p.Action || got.Resource != p.Resource || got.Transport != p.Transport || !slices.Equal(got.Callers, callers) ||
			got.MaxRequest != p.Limits.ProductMaxRequestBytes || got.MaxResponse != p.Limits.ProductMaxResponseBytes {
			t.Errorf("Go registry drift: %s", name)
		}
		delete(registry, name)
	}
	if len(registry) != 0 {
		t.Errorf("unmapped product operations: %d", len(registry))
	}
}

func (pin artifacts) checkControlPlane(t *testing.T, policy map[string]capability) {
	var m struct {
		SchemaVersion                  int
		Gaps                           []json.RawMessage
		InternalKFSOperationExclusions []struct{ KFSOperationID, ReasonCode, Reason string }
	}
	pin.load(t, gaps, &m)
	if m.SchemaVersion != 2 || m.Gaps == nil || len(m.Gaps) != 0 || len(m.InternalKFSOperationExclusions) != 2 {
		t.Fatal("review product operation gaps")
	}
	for _, id := range []string{domain.ListRemoteSpaces, domain.ProvisionSpace, domain.DeleteRemoteSpace, domain.RevokeSpaceGrant, domain.FreezeWorkspace, domain.ActivateWorkspace} {
		scope := domain.LifecycleScope{Tenant: uuid.NewString(), Control: uuid.NewString(), Trace: uuid.NewString(), Operation: id}
		switch id {
		case domain.RevokeSpaceGrant, domain.DeleteRemoteSpace:
			scope.Remote = uuid.NewString()
		case domain.FreezeWorkspace, domain.ActivateWorkspace:
			scope.Trace = "sha256:" + strings.Repeat("a", 64)
			found := false
			for _, x := range m.InternalKFSOperationExclusions {
				if x.KFSOperationID == id && x.ReasonCode == "INTERNAL_CONTROL_PLANE_ONLY" && x.Reason != "" {
					found = true
				}
			}
			if !found {
				t.Errorf("missing internal operation exclusion: %s", id)
			}
		}
		op := policy[id]
		if _, exposed := domain.ProductSpec(id); exposed || scope.Action() == "" || scope.Action() != op.Action || !slices.Contains(op.AllowedCallerKinds, "internal_worker") {
			t.Errorf("control-plane operation drift: %s", id)
		}
	}
}
