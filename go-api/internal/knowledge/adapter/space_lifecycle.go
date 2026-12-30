package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type LifecycleClient struct {
	Client  *SpaceClient
	Issue   domain.IssueLifecycle
	Timeout time.Duration
}

func (l *LifecycleClient) authorize(ctx context.Context, s domain.LifecycleScope) (string, error) {
	if l == nil || l.Client == nil || l.Issue == nil || s.Action() == "" || l.Timeout <= 0 {
		return "", domain.ErrProductOperation
	}
	token, err := l.Issue(ctx, s)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", domain.ErrSpaceDenied
	}
	return token, nil
}

func (l *LifecycleClient) request(ctx context.Context, s domain.LifecycleScope, token, path string, body domain.Object, expected ...int) (domain.Object, error) {
	data := []byte(nil)
	method := http.MethodGet
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return nil, domain.ErrProductRequest
		}
		method = http.MethodPost
	}
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	r, err := l.Client.request(ctx, method, l.Client.endpoint+path, token, s.Trace, "", data)
	if err != nil {
		return nil, knowledgeTransportError(ctx, err)
	}
	defer r.Body.Close()
	media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	if media != "application/json" && !strings.HasSuffix(media, "+json") {
		return nil, domain.ErrRetrieval
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, knowledgeTransportError(ctx, err)
	}
	if len(raw) > limit || !utf8.Valid(raw) {
		return nil, domain.ErrRetrieval
	}
	var obj domain.Object
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&obj) != nil || obj == nil || d.Decode(new(any)) != io.EOF {
		return nil, domain.ErrRetrieval
	}
	if !slices.Contains(expected, r.StatusCode) {
		if s.Operation == domain.RevokeSpaceGrant && r.StatusCode == 409 && obj["code"] == "CAPABILITY_SPACE_DELETED" {
			return nil, domain.ErrRemoteSpaceDeleted
		}
		return nil, domain.ProductRejection(r.StatusCode, nil)
	}
	return obj, nil
}

func lifecycleNumber(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	return i, err == nil
}

func remoteSpace(tenant string, v domain.Object) (domain.RemoteSpace, error) {
	normalizeKeys(v, "tenant_id")
	id, _ := v["id"].(string)
	slug, _ := v["slug"].(string)
	rev, ok := lifecycleNumber(v["revision"])
	if !ok || rev < 1 || uuid.Validate(id) != nil || slug == "" || utf8.RuneCountInString(slug) > 160 || v["tenant_id"] != tenant {
		return domain.RemoteSpace{}, domain.ErrRetrieval
	}
	return domain.RemoteSpace{ID: id, ProvisioningKey: fmt.Sprintf("dify:%s:%s", tenant, slug), Revision: rev}, nil
}

// List the remote namespace using one bounded grant for the whole traversal.
// A repeated cursor or a partial page failure cannot prove an empty namespace.
func (l *LifecycleClient) List(ctx context.Context, tenant, control string) ([]domain.RemoteSpace, error) {
	s := domain.LifecycleScope{Tenant: tenant, Control: control, Trace: uuid.NewString(), Operation: domain.ListRemoteSpaces}
	token, err := l.authorize(ctx, s)
	if err != nil {
		return nil, err
	}
	path := "/knowledge-spaces?limit=100"
	seen := map[string]bool{}
	var result []domain.RemoteSpace
	for {
		page, err := l.request(ctx, s, token, path, nil, 200)
		if err != nil {
			return nil, err
		}
		normalizeKeys(page, "next_cursor")
		items, ok := page["items"].([]any)
		if !ok || len(items)+len(result) > 10000 {
			return nil, domain.ErrRetrieval
		}
		for _, v := range items {
			obj, _ := v.(domain.Object)
			item, err := remoteSpace(tenant, obj)
			if err != nil {
				return nil, err
			}
			result = append(result, item)
		}
		value := page["next_cursor"]
		delete(page, "items")
		delete(page, "next_cursor")
		if len(page) > 0 {
			return nil, domain.ErrRetrieval
		}
		if value == nil {
			return result, nil
		}
		cursor, ok := value.(string)
		if !ok || seen[cursor] || len(seen) >= 10000 {
			return nil, domain.ErrRetrieval
		}
		seen[cursor] = true
		path = "/knowledge-spaces?limit=100&cursor=" + url.QueryEscape(cursor)
	}
}

func (l *LifecycleClient) Cutover(ctx context.Context, c domain.CutoverCommand) (domain.CutoverAck, error) {
	var empty domain.CutoverAck
	if expected, err := domain.EmptyCutover(c.Tenant, c.Operation, c.Revision); err != nil || expected != c {
		return empty, domain.ErrProductOperation
	}
	token, err := l.authorize(ctx, c.LifecycleScope)
	if err != nil {
		return empty, err
	}
	endpoint, id, rev, applied, stamp := "activate", "activation_id", "activation_revision", "active", "activated_at"
	body := domain.Object{"sourceRevisionDigest": c.Digest}
	if c.Operation == domain.FreezeWorkspace {
		endpoint, id, rev, applied, stamp = "freeze", "freeze_id", "freeze_revision", "frozen", "frozen_at"
		body["freezeId"], body["freezeRevision"], body["sourceTaskWatermark"] = c.Trace, c.Revision, 0
	} else {
		body["activationId"], body["activationRevision"] = c.Trace, c.Revision
	}
	v, err := l.request(ctx, c.LifecycleScope, token, "/internal/dify-integration/"+endpoint, body, 200)
	if err != nil {
		return empty, err
	}
	normalizeKeys(v, id, rev, stamp, "updated_at", "source_revision_digest", "namespace_id", "source_task_watermark")
	if c.Operation == domain.FreezeWorkspace {
		n, ok := lifecycleNumber(v["source_task_watermark"])
		if !ok || n != 0 {
			return empty, domain.ErrRetrieval
		}
		delete(v, "source_task_watermark")
	}
	n, ok := lifecycleNumber(v[rev])
	if len(v) != 9 || !ok || n != c.Revision || v[id] != c.Trace || v["source_revision_digest"] != c.Digest || v["namespace_id"] != c.Tenant || v[applied] != true {
		return empty, domain.ErrRetrieval
	}
	did, hasDid := v["applied"].(bool)
	replay, hasReplay := v["replayed"].(bool)
	at, _ := v[stamp].(string)
	updated, _ := v["updated_at"].(string)
	first, e1 := time.Parse(time.RFC3339Nano, at)
	last, e2 := time.Parse(time.RFC3339Nano, updated)
	if !hasDid || !hasReplay || did == replay || e1 != nil || e2 != nil {
		return empty, domain.ErrRetrieval
	}
	return domain.CutoverAck{Effective: first.UTC(), Updated: last.UTC(), Applied: did, Replayed: replay}, nil
}
