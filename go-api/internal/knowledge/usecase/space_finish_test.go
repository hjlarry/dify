package usecase

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type finishStore struct {
	initialAccess
	queued []domain.SourceFinish
	retry  []bool
}

func (f *finishStore) EnqueueSourceFinish(_ context.Context, j domain.SourceFinish) error {
	f.queued = append(f.queued, j)
	return nil
}
func (f *finishStore) ClaimSourceFinish(context.Context) (*domain.SourceFinish, error) {
	if len(f.queued) == 0 {
		return nil, nil
	}
	j := f.queued[0]
	f.queued = f.queued[1:]
	return &j, nil
}
func (f *finishStore) SettleSourceFinish(_ context.Context, _ domain.SourceFinish, retry bool) error {
	f.retry = append(f.retry, retry)
	return nil
}

func TestSourceFinishRecovery(t *testing.T) {
	ctx := t.Context()
	s, target, space := productService(t)
	store := &finishStore{}
	s.Store = store
	session := sourceSession{s, target}
	src, flow := initialEntry(space), initialRun(space, "queued")
	m := domain.ImportMarker{Workflow: "wf", Kind: "website-crawl-import", Policy: domain.Object{"enabled": true, "mode": "interval"}}
	meta := src["metadata"].(domain.Object)
	var writes, policyWrites, revision int
	var failState, failPolicy error
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, call domain.ProductCall) (any, error) {
		switch g.Operation {
		case "getSourceWorkflow":
			return flow, nil
		case "getSource":
			return src, nil
		case "updateSource":
			if failState != nil {
				return nil, failState
			}
			p := call.Payload.(domain.Object)
			if p["expectedVersion"] != src["version"] {
				t.Fatal(p)
			}
			writes++
			maps.Copy(meta, p["metadata"].(domain.Object))
			src["status"], src["version"] = p["status"], writes+1
			return src, nil
		case "getSourceSyncPolicy":
			if revision == 0 {
				return nil, domain.SpaceRejection(404)
			}
			return domain.Object{"id": "p", "sourceId": "s", "knowledgeSpaceId": space, "mode": "interval", "enabled": true, "expectedSourceVersion": 2, "revision": revision, "createdAt": initialAt, "updatedAt": initialAt}, nil
		case "updateSourceSyncPolicy":
			policyWrites++
			body := call.Payload.(domain.Object)
			if body["expectedSourceVersion"] != src["version"] || body["expectedRevision"] != int64(0) || body["mode"] != "interval" {
				t.Fatal(body)
			}
			return nil, failPolicy
		default:
			t.Fatal(g.Operation)
			return nil, nil
		}
	}
	for range 2 {
		if err := session.markPending(ctx, "s", m); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 1 || src["status"] != "syncing" {
		t.Fatal(src)
	}
	work := func(retry bool) {
		t.Helper()
		if err := session.enqueueFinish(ctx, "s", "wf"); err != nil {
			t.Fatal(err)
		}
		if err := s.RunSourceFinishes(ctx, 5); err != nil || !reflect.DeepEqual(store.retry, []bool{retry}) {
			t.Fatal(err, store.retry, retry)
		}
		store.retry = nil
	}
	for _, state := range []string{"queued", "running", "crawling", "importing", "syncing"} {
		flow["state"] = state
		work(true)
	}
	flow["state"] = "failed"
	flow["lastErrorCode"] = "DOCUMENT_COMPILATION_FAILED"
	work(false)
	ended := meta["lastImport"].(domain.Object)
	if writes != 2 || ended["state"] != "failed" || ended["errorCode"] != nil || meta["pendingImport"] != nil || src["status"] != "error" {
		t.Fatal(meta)
	}
	work(false)
	if writes != 2 {
		t.Fatal("failure applied twice")
	}
	failState = domain.SpaceRejection(409)
	retry := domain.Object{"source_id": "s", "id": "wf"}
	if err := session.resumeImport(ctx, retry); err != nil || len(store.queued) != 1 {
		t.Fatal(err)
	}
	store.queued = nil
	failState = nil
	if err := session.resumeImport(ctx, retry); err != nil || len(store.queued) != 1 || writes != 3 || src["status"] != "syncing" {
		t.Fatal(err, src)
	}
	flow["state"] = "completed"
	failPolicy = domain.SpaceRejection(400)
	if err := s.RunSourceFinishes(ctx, 5); err != nil || !reflect.DeepEqual(store.retry, []bool{true}) {
		t.Fatal(err, store.retry)
	}
	store.retry = nil
	ended = meta["lastImport"].(domain.Object)
	if writes != 4 || src["status"] != "active" || ended["state"] != "completed" || ended["policyRevision"] != int64(0) {
		t.Fatal(src)
	}
	failPolicy = domain.SpaceRejection(409)
	work(true)
	revision = 1
	work(false)
	if writes != 4 || policyWrites != 3 {
		t.Fatal(writes, policyWrites)
	}
	newer := m
	newer.Workflow = "newer"
	meta["pendingImport"] = newer.Pending()
	work(false)
	if writes != 4 || policyWrites != 3 {
		t.Fatal("newer import overwritten")
	}
	flow["sourceId"] = "foreign"
	if err := session.finishImport(ctx, "s", "wf"); !errors.Is(err, domain.ErrProductOperation) {
		t.Fatal(err)
	}
}
