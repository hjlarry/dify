package usecase

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func initialRun(space, state string) domain.Object {
	return domain.Object{"id": "wf", "sourceId": "s", "knowledgeSpaceId": space, "state": state, "createdAt": initialAt, "updatedAt": initialAt, "kind": "crawl", "checkpoint": "saved", "executionAttempts": 1, "maxExecutionAttempts": 3, "progressCompleted": 2, "progressFailed": 0, "progressSkipped": 0}
}

func TestInitialSourceResume(t *testing.T) {
	ctx := t.Context()
	svc, p, remote := productService(t)
	job := initialJob(t, initialWebsite)
	job.Control, job.Tenant, job.Account = p.Control, p.Tenant, p.User
	src := initialEntry(remote)
	src["metadata"].(domain.Object)["clientRequestId"] = "initial-website-source:op"
	var calls []string
	svc.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		calls = append(calls, g.Operation)
		switch g.Operation {
		case "listSources":
			return domain.Object{"items": []any{src}}, nil
		case "importSelectedSourceCrawl":
			if c.Idempotency != "initial-website-source:op:crawl-import" {
				t.Fatal(c.Idempotency)
			}
			return initialRun(remote, "running"), nil
		case "getSourceWorkflow":
			if g.Resource != "wf" {
				t.Fatal(g.Resource)
			}
			return initialRun(remote, "completed"), nil
		case "getSource":
			return src, nil
		case "updateSource":
			v := c.Payload.(domain.Object)
			if g.Resource != "s" || v["expectedVersion"] != 1 || v["status"] != "active" || v["metadata"].(domain.Object)["preview"] != false {
				t.Fatal(v)
			}
			src["metadata"], src["status"], src["version"] = v["metadata"], v["status"], 2
			return src, nil
		case "getSourceSyncPolicy":
			return nil, &domain.ProductFailure{Status: 404}
		case "updateSourceSyncPolicy":
			v := c.Payload.(domain.Object)
			if v["mode"] != "interval" || v["enabled"] != true || v["expectedRevision"] != int64(0) || v["expectedSourceVersion"] != 2 {
				t.Fatal(v)
			}
			return domain.Object{"id": "policy", "sourceId": "s", "knowledgeSpaceId": remote, "mode": "interval", "enabled": true, "expectedSourceVersion": 2, "revision": 3, "createdAt": initialAt, "updatedAt": initialAt}, nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	if result := svc.importInitial(ctx, &job); result != domain.SourcePending || job.Workflow != "wf" {
		t.Fatal(result, calls)
	}
	calls = nil
	if result := svc.importInitial(ctx, &job); result != domain.SourceImported || !slices.Equal(calls, []string{"getSourceWorkflow", "getSource", "updateSource", "getSourceSyncPolicy", "updateSourceSyncPolicy"}) {
		t.Fatal(result, calls)
	}
	calls = nil
	if result := svc.importInitial(ctx, &job); result != domain.SourceImported || slices.Contains(calls, "updateSource") {
		t.Fatal(result, calls)
	}
}

func TestInitialFailedCompilation(t *testing.T) {
	svc, p, remote := productService(t)
	job := initialJob(t, initialWebsite)
	job.Tenant, job.Account, job.Control, job.Workflow = p.Tenant, p.User, p.Control, "wf"
	count := 0
	svc.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		switch g.Operation {
		case "getSourceWorkflow":
			run := initialRun(remote, "failed")
			run["failure"] = domain.Object{"category": "dependency", "code": "SOURCE_DOCUMENT_COMPILATION_FAILED", "message": "secret", "retryPolicy": "manual"}
			return run, nil
		case "getSource":
			return initialEntry(remote), nil
		case "updateSource":
			count++
			if count == 1 {
				return nil, &domain.ProductFailure{Status: 409}
			}
			body := c.Payload.(domain.Object)
			meta := body["metadata"].(domain.Object)
			detail := meta["initialImport"].(domain.Object)
			if body["status"] != "disabled" || meta["preview"] != false || detail["workflowId"] != "wf" || detail["state"] != "failed" || detail["errorMessage"] == "secret" || detail["errorCode"] != "SOURCE_DOCUMENT_COMPILATION_FAILED" || detail["syncPolicy"].(domain.Object)["enabled"] != true {
				t.Fatal(body)
			}
			return initialEntry(remote), nil
		default:
			t.Fatal(g.Operation)
			return nil, nil
		}
	}
	if result := svc.importInitial(t.Context(), &job); result != domain.SourcePending {
		t.Fatal(result)
	}
	if result := svc.importInitial(t.Context(), &job); result != domain.SourceFailed || count != 2 {
		t.Fatal(result, count)
	}
}

func TestInitialDeniedAndRetry(t *testing.T) {
	svc, p, _ := productService(t)
	job := initialJob(t, initialWebsite)
	job.Tenant, job.Account, job.Control = p.Tenant, p.User, p.Control
	for reason, want := range map[error]domain.InitialOutcome{
		domain.ErrProductAccess:    domain.SourceFailed,
		domain.SpaceRejection(404): domain.SourceFailed,
		domain.SpaceRejection(422): domain.SourceFailed,
		domain.SpaceRejection(429): domain.SourcePending,
		domain.ErrRetrieval:        domain.SourcePending,
		context.DeadlineExceeded:   domain.SourcePending,
	} {
		svc.ProductJSON = func(context.Context, domain.SpaceGrant, domain.ProductCall) (any, error) { return nil, reason }
		if result := svc.importInitial(t.Context(), &job); result != want {
			t.Fatal(reason, result)
		}
	}
}

func TestInitialWebsitePreview(t *testing.T) {
	ctx := t.Context()
	svc, target, remote := productService(t)
	job := initialJob(t, initialWebsite)
	job.Payload["preview_job_id"] = "preview"
	plan, err := prepareInitial(job)
	if err != nil {
		t.Fatal(err)
	}
	run := initialImport{sourceSession{svc, target}, plan}
	if _, err = run.startWorkflow(ctx, &job, "s"); !errors.Is(err, domain.ErrProductRequest) {
		t.Fatal(err)
	}
	job.Payload["preview_configuration_fingerprint"] = "789da547c4848280b82eed766c2af7554adacee2ee2f349a4cccf5f0cb3c8a31"
	run.plan, err = prepareInitial(job)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	var fail error
	svc.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		calls = append(calls, g.Operation)
		switch g.Operation {
		case "consumeNamespaceSourcePreview":
			if g.Resource != "s" || c.Payload.(domain.Object)["previewJobId"] != "preview" {
				t.Fatal(g.Resource, c.Payload)
			}
			return domain.Object{"workflowId": "wf"}, fail
		case "getSourceWorkflow":
			if g.Resource != "wf" {
				t.Fatal(g.Resource)
			}
			return initialRun(remote, "running"), nil
		case "getSource":
			return initialEntry(remote), nil
		case "updateSource":
			body := c.Payload.(domain.Object)
			meta := body["metadata"].(domain.Object)
			detail := meta["initialImport"].(domain.Object)
			if body["status"] != "disabled" || meta["preview"] != false || detail["errorCode"] != "PREVIEW_EXPIRED" || detail["state"] != "failed" {
				t.Fatal(body)
			}
			return initialEntry(remote), nil
		}
		t.Fatal(g.Operation)
		return nil, domain.ErrRetrieval
	}
	for _, status := range []int{404, 429, 422} {
		calls = nil
		fail = &domain.ProductFailure{Status: status, Details: domain.Object{"code": "PREVIEW_EXPIRED", "message": "Select again"}}
		_, err = run.startWorkflow(ctx, &job, "s")
		want := []string{"consumeNamespaceSourcePreview"}
		if status == 422 {
			want = append(want, "getSource", "updateSource")
		}
		if !errors.Is(err, domain.SpaceRejection(status)) || job.Workflow != "" || !slices.Equal(calls, want) {
			t.Fatal(status, calls, err, job.Workflow)
		}
	}
	calls, fail = nil, nil
	if result, err := run.startWorkflow(ctx, &job, "s"); err != nil || job.Workflow != "wf" || result["id"] != "wf" || !slices.Equal(calls, []string{"consumeNamespaceSourcePreview", "getSourceWorkflow"}) {
		t.Fatal(result, err, calls)
	}
}
