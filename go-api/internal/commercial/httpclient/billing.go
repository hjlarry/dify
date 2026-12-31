package httpclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

type billingClient struct{ main, quota, network upstream }

func (c *billingClient) FreezeType(ctx context.Context, email string) (string, error) {
	var out struct {
		Frozen *bool  `json:"data"`
		Type   string `json:"freezeType"`
	}
	if err := c.main.request(ctx, "GET", "/account/in-freeze", url.Values{"email": {email}}, nil, nil, &out); err != nil {
		return "", err
	}
	if out.Frozen == nil {
		return "", errResponse
	}
	if !*out.Frozen {
		return "", nil
	}
	if out.Type == "email_domain_suspended" {
		return out.Type, nil
	}
	return "freeze", nil
}

// Kratos emits int64 fields as decimal strings. json.Number also accepts
// JSON numbers and keeps their precision until validation.
func numbers(values ...json.Number) bool {
	for _, value := range values {
		if _, err := value.Int64(); err != nil {
			return false
		}
	}
	return true
}

func billingReadError(ctx context.Context, err error) error {
	if ctx.Err() == nil && billingFailure(err) == commercial.ErrBillingUnavailable {
		return errors.Join(commercial.ErrBillingUnavailable, err)
	}
	return err
}

func (c *billingClient) GetTenantEntitlements(ctx context.Context, tenantID string) (commercial.TenantEntitlements, error) {
	return c.Subscription(ctx, tenantID, false)
}

func (c *billingClient) Subscription(ctx context.Context, tenantID string, excludeVectorSpace bool) (commercial.TenantEntitlements, error) {
	var e commercial.TenantEntitlements
	if tenantID == "" {
		return e, commercial.ErrInvalidQuota
	}
	var info struct {
		Enabled       *bool          `json:"enabled"`
		Subscription  map[string]any `json:"subscription"`
		Members, Apps *quota
		Knowledge     *quota      `json:"knowledge_rate_limit"`
		Documents     *quota      `json:"documents_upload_quota"`
		Vector        *quota      `json:"vector_space"`
		Docs          string      `json:"docs_processing"`
		Logo          bool        `json:"can_replace_logo"`
		Balancing     bool        `json:"model_load_balancing_enabled"`
		Next          json.Number `json:"next_credit_reset_date"`
		Depth         json.Number `json:"workflow_max_tree_depth"`
	}
	query := url.Values{"tenant_id": {tenantID}, "exclude_vector_space": {strconv.FormatBool(excludeVectorSpace)}}
	if err := c.main.request(ctx, "GET", "/subscription/info", query, nil, nil, &info); err != nil {
		return e, billingReadError(ctx, err)
	}
	plan, _ := info.Subscription["plan"].(string)
	depth, err := info.Depth.Int64()
	if info.Enabled == nil || (plan != "sandbox" && plan != "professional" && plan != "team") || err != nil || depth <= 0 || !numbers(info.Next) {
		return e, errResponse
	}
	quotas := map[string]commercial.Quota{}
	limits := map[string]int64{"workflow_max_tree_depth": depth}
	for k, q := range map[string]*quota{"members": info.Members, "apps": info.Apps, "knowledge_rate_limit": info.Knowledge, "documents_upload_quota": info.Documents, "vector_space": info.Vector} {
		if q == nil {
			if k == "vector_space" {
				continue
			}
			return e, errResponse
		}
		limit, err := q.Limit.Int64()
		size, serr := q.Size.Float64()
		if err != nil || serr != nil {
			return e, errResponse
		}
		quotas[k] = commercial.Quota{Size: size, Limit: limit, UsageUnknown: q.UsageUnknown}
		limits[k] = limit
	}
	next, _ := info.Next.Int64()
	if v, ok := info.Subscription["paid_period_end"].(string); ok {
		unix, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return e, errResponse
		}
		info.Subscription["paid_period_end"] = unix
	}
	return commercial.TenantEntitlements{Plan: plan, BillingEnabled: *info.Enabled, Subscription: info.Subscription,
		Limits: limits, Quotas: quotas, DocsProcessing: info.Docs, NextCreditResetDate: next,
		FeatureFlags: map[string]bool{"can_replace_logo": info.Logo, "model_load_balancing_enabled": info.Balancing}}, nil
}

type quota struct {
	Size, Limit  json.Number
	UsageUnknown bool `json:"usage_unknown"`
}

func (c *billingClient) Meters(ctx context.Context, tenantID string) (map[string]commercial.Meter, error) {
	var result map[string]*struct {
		Usage, Limit json.Number
		Reset        json.Number `json:"reset_date"`
	}
	if err := c.quota.request(ctx, "GET", "/quota/info", url.Values{"tenant_id": {tenantID}}, nil, nil, &result); err != nil {
		return nil, err
	}
	out := make(map[string]commercial.Meter)
	for _, key := range []string{commercial.Workflow, commercial.Trigger, "app_runs"} {
		m := result[key]
		if m == nil {
			if key == "app_runs" {
				continue
			}
			return nil, errResponse
		}
		if !numbers(m.Usage, m.Limit, m.Reset) {
			return nil, errResponse
		}
		v, _ := m.Usage.Int64()
		limit, _ := m.Limit.Int64()
		reset, _ := m.Reset.Int64()
		out[key] = commercial.Meter{Usage: v, Limit: limit, ResetDate: reset}
	}
	return out, nil
}

func (c *billingClient) CheckQuota(ctx context.Context, tenantID, resource string, amount int64) (commercial.QuotaCheckResult, error) {
	if resource == "workflow_run" {
		resource = commercial.Workflow
	}
	return c.Reserve(ctx, commercial.QuotaRequest{TenantID: tenantID, Resource: resource, Amount: amount, RequestID: uuid.NewString()})
}

func validScope(tenantID, feature, bucket string) bool {
	if tenantID == "" {
		return false
	}
	switch feature {
	case commercial.Credits:
		return bucket == commercial.Paid || bucket == commercial.Trial
	case commercial.Workflow, commercial.Trigger:
		return bucket == ""
	}
	return false
}
func payload(q commercial.QuotaRequest) (map[string]any, error) {
	if !validScope(q.TenantID, q.Resource, q.Bucket) || q.RequestID == "" || q.Amount <= 0 {
		return nil, commercial.ErrInvalidQuota
	}
	if q.Meta == nil {
		q.Meta = map[string]string{}
	}
	return map[string]any{"tenant_id": q.TenantID, "request_id": q.RequestID, "feature_key": q.Resource, "bucket": q.Bucket, "amount": q.Amount, "meta": q.Meta}, nil
}

func (c *billingClient) Reserve(ctx context.Context, q commercial.QuotaRequest) (commercial.QuotaCheckResult, error) {
	var result commercial.QuotaCheckResult
	body, err := payload(q)
	if err != nil {
		return result, err
	}
	var out struct {
		ID                  *string `json:"reservation_id"`
		Available, Reserved json.Number
	}
	if err = c.quota.request(ctx, "POST", "/quota/reserve", nil, nil, body, &out); err != nil {
		return result, err
	}
	if out.ID == nil || !numbers(out.Available, out.Reserved) {
		return result, errResponse
	}
	result.RemainingUnits, _ = out.Available.Int64()
	result.ReservationID = *out.ID
	result.Allowed = *out.ID != ""
	if !result.Allowed {
		result.DenyCode = "quota_exceeded"
	}
	return result, nil
}

func (c *billingClient) ReportUsage(ctx context.Context, report commercial.UsageReport) error {
	return c.settle(ctx, "commit", report)
}
func (c *billingClient) Release(ctx context.Context, report commercial.UsageReport) error {
	return c.settle(ctx, "release", report)
}
func (c *billingClient) settle(ctx context.Context, op string, r commercial.UsageReport) error {
	if !validScope(r.TenantID, r.Resource, r.Bucket) || r.ReservationID == "" || r.ActualAmount < 0 {
		return commercial.ErrInvalidQuota
	}
	body := map[string]any{"tenant_id": r.TenantID, "feature_key": r.Resource, "reservation_id": r.ReservationID, "bucket": r.Bucket}
	if op == "commit" {
		if r.Meta == nil {
			r.Meta = map[string]string{}
		}
		body["actual_amount"] = r.ActualAmount
		body["meta"] = r.Meta
	}
	var out struct{ Available, Reserved, Refunded, Released json.Number }
	if err := c.quota.request(ctx, "POST", "/quota/"+op, nil, nil, body, &out); err != nil {
		return err
	}
	amount := out.Refunded
	if op == "release" {
		amount = out.Released
	}
	if !numbers(out.Available, out.Reserved, amount) {
		return errResponse
	}
	return nil
}

func (c *billingClient) Balance(ctx context.Context, tenantID, bucket string) (commercial.Balance, error) {
	var b commercial.Balance
	if !validScope(tenantID, commercial.Credits, bucket) {
		return b, commercial.ErrInvalidQuota
	}
	query := url.Values{"tenant_id": {tenantID}, "feature_key": {commercial.Credits}, "bucket": {bucket}}
	var out struct {
		Quota, Usage, Available, Reserved json.Number
		Exhausted                         json.Number `json:"exhausted_at"`
	}
	if err := c.quota.request(ctx, "GET", "/quota/balance", query, nil, nil, &out); err != nil {
		return b, billingReadError(ctx, err)
	}
	if !numbers(out.Quota, out.Usage, out.Available, out.Reserved, out.Exhausted) {
		return b, errResponse
	}
	b.Quota, _ = out.Quota.Int64()
	b.Usage, _ = out.Usage.Int64()
	b.Available, _ = out.Available.Int64()
	b.Reserved, _ = out.Reserved.Int64()
	b.ExhaustedAt, _ = out.Exhausted.Int64()
	return b, nil
}

func (c *billingClient) ConsumeCapped(ctx context.Context, q commercial.QuotaRequest) (int64, error) {
	if q.Resource != commercial.Credits {
		return 0, commercial.ErrInvalidQuota
	}
	body, err := payload(q)
	if err != nil {
		return 0, err
	}
	var out struct{ Deducted, Available, Reserved, Quota, Usage json.Number }
	if err = c.quota.request(ctx, "POST", "/quota/consume-capped", nil, nil, body, &out); err != nil {
		return 0, err
	}
	n, err := out.Deducted.Int64()
	if err != nil || n < 0 || n > q.Amount || !numbers(out.Available, out.Reserved, out.Quota, out.Usage) {
		return 0, errResponse
	}
	return n, nil
}

type planItem struct {
	Plan       string          `json:"plan"`
	Expiration json.RawMessage `json:"expiration_date"`
}

func (c *billingClient) planBatch(ctx context.Context, batch []string) (map[string]planItem, error) {
	var out struct {
		Data map[string]planItem `json:"data"`
	}
	err := c.main.request(ctx, "POST", "/subscription/plan/batch", nil, nil, map[string]any{"tenant_ids": batch}, &out)
	return out.Data, err
}

func (c *billingClient) Plans(ctx context.Context, ids []string) (map[string]string, error) {
	result := make(map[string]string, len(ids))
	for len(ids) > 0 {
		n := min(200, len(ids))
		batch := ids[:n]
		items, err := c.planBatch(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, id := range batch {
			plan := items[id].Plan
			switch plan {
			case "team", "professional", "sandbox":
				result[id] = plan
			default:
				e, err := c.Subscription(ctx, id, true)
				if err != nil {
					return nil, err
				}
				result[id] = e.Plan
			}
		}
		ids = ids[n:]
	}
	return result, nil
}

func (c *billingClient) VectorSpace(ctx context.Context, tenant string, bypassCache bool) (commercial.Quota, error) {
	var out quota
	query := url.Values{"tenant_id": {tenant}, "bypass_cache": {strconv.FormatBool(bypassCache)}}
	if err := c.main.request(ctx, "GET", "/subscription/vector-space", query, nil, nil, &out); err != nil {
		return commercial.Quota{}, err
	}
	size, err := out.Size.Float64()
	limit, lerr := out.Limit.Int64()
	if err != nil || lerr != nil {
		return commercial.Quota{}, errResponse
	}
	return commercial.Quota{Size: size, Limit: limit, UsageUnknown: out.UsageUnknown}, nil
}

func (c *billingClient) KnowledgeRateLimit(ctx context.Context, tenant string) (int64, error) {
	if tenant == "" {
		return 0, commercial.ErrInvalidQuota
	}
	var out struct {
		Plan  string      `json:"subscription_plan"`
		Limit json.Number `json:"limit"`
	}
	if err := c.main.request(ctx, "GET", "/subscription/knowledge-rate-limit", url.Values{"tenant_id": {tenant}}, nil, nil, &out); err != nil {
		return 0, err
	}
	limit, err := out.Limit.Int64()
	if err != nil || (out.Plan != "sandbox" && out.Plan != "professional" && out.Plan != "team") {
		return 0, errResponse
	}
	return limit, nil
}

func (c *billingClient) DeleteAccount(ctx context.Context, account string) error {
	return c.accountAction(ctx, "DELETE", "/account", url.Values{"accountId": {account}}, nil)
}

func (c *billingClient) AccountDeletionFeedback(ctx context.Context, email, feedback string) error {
	return c.accountAction(ctx, "POST", "/account/delete-feedback", nil, map[string]string{"email": email, "feedback": feedback})
}

func (c *billingClient) accountAction(ctx context.Context, method, path string, query url.Values, body any) error {
	var out struct {
		Message *string `json:"message"`
	}
	if err := c.main.request(ctx, method, path, query, nil, body, &out); err != nil {
		return err
	}
	if out.Message == nil {
		return errResponse
	}
	return nil
}

func (c *billingClient) CleanupExemptions(ctx context.Context) ([]string, error) {
	var out struct {
		Data []struct {
			Tenant string `json:"tenant_id"`
		} `json:"data"`
	}
	if err := c.main.request(ctx, "GET", "/subscription/cleanup/whitelist", nil, nil, nil, &out); err != nil {
		return nil, err
	}
	if out.Data == nil {
		return nil, errResponse
	}
	ids := make([]string, 0, len(out.Data))
	for _, row := range out.Data {
		id, err := uuid.Parse(row.Tenant)
		if err != nil {
			return nil, errResponse
		}
		ids = append(ids, id.String())
	}
	return ids, nil
}

// Only explicit sandbox records carrying an expiration are eligible.
// The billing service uses -1 for a workspace that was never subscribed.
func (c *billingClient) SandboxExpirations(ctx context.Context, ids []string) (map[string]int64, error) {
	result := make(map[string]int64, len(ids))
	for len(ids) > 0 {
		n := min(200, len(ids))
		batch := ids[:n]
		items, err := c.planBatch(ctx, batch)
		if err != nil {
			return nil, err
		}
		if items == nil {
			return nil, errResponse
		}
		for _, id := range batch {
			item := items[id]
			if item.Plan != "sandbox" {
				continue
			}
			var date json.Number
			if json.Unmarshal(item.Expiration, &date) != nil {
				continue
			}
			if ts, err := date.Int64(); err == nil && (ts == -1 || ts > 0) {
				result[id] = ts
			}
		}
		ids = ids[n:]
	}
	return result, nil
}
