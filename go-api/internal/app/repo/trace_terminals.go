package repo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) PendingTraceTerminals(ctx context.Context) ([]domain.TraceSnapshot, error) {
	rows, err := sqlc.New(s.Pool).PendingTraceTerminals(ctx)
	if err != nil {
		return nil, err
	}
	pending := make([]domain.TraceSnapshot, len(rows))
	for i, r := range rows {
		pending[i] = traceSnapshot(r)
	}
	return pending, nil
}

// An empty tree without an error rotates an unfinished source behind other
// candidates. Never replace a committed terminal or another worker's success.
func (s *Store) StoreTraceTerminal(ctx context.Context, snap domain.TraceSnapshot, tree domain.TraceTree, code string) error {
	p := sqlc.SaveTraceTerminalParams{
		Tenant: snap.Ref.Tenant, App: snap.Ref.App, Run: snap.Ref.ID, Observed: traceTime(snap.Observed), At: traceTime(time.Now()), Code: code,
	}
	if len(tree.Spans) > 0 {
		if tree.TraceID != snap.TraceID || code != "" {
			return domain.ErrTracePayload
		}
		raw, err := json.Marshal(tree)
		if err != nil {
			return err
		}
		p.Payload, p.Root = raw, tree.Spans[0].ID
	}
	return sqlc.New(s.Pool).SaveTraceTerminal(ctx, p)
}

func traceString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func traceMetadata(s domain.TraceSnapshot, user, conversation, app, workspace string) map[string]any {
	m := map[string]any{"tenant_id": s.Ref.Tenant, "app_id": s.Ref.App, "app_name": app, "workspace_name": workspace,
		"trace_event_id": uuid.New().String(), "trace_session_id": s.Session}
	if user != "" {
		m["user_id"] = user
	}
	if conversation != "" {
		m["conversation_id"] = conversation
	}
	return m
}

func (s *Store) TraceMessageRecord(ctx context.Context, snap domain.TraceSnapshot) (domain.TraceMessage, error) {
	r, err := sqlc.New(s.Pool).TraceMessageRecord(ctx, sqlc.TraceMessageRecordParams{
		Tenant: snap.Ref.Tenant, App: snap.Ref.App, Run: snap.Ref.ID, Source: snap.Source,
	})
	if err != nil {
		return domain.TraceMessage{}, missing(err, domain.ErrTraceSource)
	}
	return traceMessage(r, snap)
}

func traceMessage(r sqlc.TraceMessageRecordRow, snap domain.TraceSnapshot) (domain.TraceMessage, error) {
	var out domain.TraceMessage
	var metadata map[string]any
	if err := json.Unmarshal([]byte(traceString(r.MessageMetadata)), &metadata); err != nil {
		metadata = nil
	}
	out.Progress = domain.TraceCompletion{
		AgentApp: r.Mode == "agent", CaptureAgent: snap.Agent, Status: r.Status, Failure: traceString(r.Error),
		Latency: &r.ProviderResponseLatency, Metadata: metadata, Created: r.CreatedAt.Time, Updated: r.UpdatedAt.Time,
		HasRequired: r.Required, Pending: r.Pending, LastFinal: r.LastFinal.Time,
	}
	out.Query = r.Query
	user := cmp.Or(r.FromEndUserID.String(), r.FromAccountID.String())
	attrs := traceMetadata(snap, user, r.Conversation, r.AppName, r.WorkspaceName)
	attrs["message_id"], attrs["status"], attrs["agent_based"], attrs["from_source"] = snap.Source, r.Status, r.AgentBased, r.FromSource
	for k, v := range map[string]string{
		"ls_provider": traceString(r.ModelProvider), "ls_model_name": traceString(r.ModelID), "end_user_session_id": traceString(r.UserSession),
		"from_end_user_id": r.FromEndUserID.String(), "from_account_id": r.FromAccountID.String(), "workflow_run_id": r.WorkflowRunID.String(),
	} {
		if v != "" {
			attrs[k] = v
		}
	}
	var input any
	d := json.NewDecoder(bytes.NewReader(r.Message))
	d.UseNumber()
	if err := d.Decode(&input); err != nil {
		return out, domain.ErrTracePayload
	}
	end := r.UpdatedAt.Time
	if !end.After(r.CreatedAt.Time) {
		end = r.CreatedAt.Time.Add(time.Duration(r.ProviderResponseLatency * 1e9))
	}
	out.Message = domain.MessageTerminal{
		Start: r.CreatedAt.Time, End: end, User: cmp.Or(traceString(r.UserSession), user), Inputs: input,
		Outputs: r.Answer, Failure: traceString(r.Error), Attributes: attrs,
	}
	return out, nil
}

func (s *Store) EnterpriseMessage(ctx context.Context, scope telemetry.Scope, id string) (telemetry.MessageRecord, error) {
	out := telemetry.MessageRecord{Scope: scope, ID: id}
	r, err := sqlc.New(s.Pool).TraceMessageRecord(ctx, sqlc.TraceMessageRecordParams{Tenant: scope.Tenant, App: scope.App, Run: uuid.Nil.String(), Source: id})
	if err != nil {
		return out, enterpriseSourceError(missing(err, domain.ErrTraceSource))
	}
	msg, err := traceMessage(r, domain.TraceSnapshot{Ref: domain.TraceRunRef{Tenant: scope.Tenant, App: scope.App}, Source: id})
	if err != nil {
		return out, enterpriseSourceError(err)
	}
	out.AppLog, out.Query = r.AppLog, r.Query
	out.Start, out.End = msg.Message.Start, msg.Message.End
	out.Inputs, out.Answer, out.Error = msg.Message.Inputs, r.Answer, msg.Message.Failure
	out.AppName, out.WorkspaceName = r.AppName, r.WorkspaceName
	out.Account, out.EndUser = r.FromAccountID.String(), r.FromEndUserID.String()
	out.Conversation, out.Mode, out.Run = r.Conversation, r.ConversationMode, r.WorkflowRunID.String()
	out.Source, out.Status = r.FromSource, r.Status
	input, output := int64(r.MessageTokens), int64(r.AnswerTokens)
	out.Usage = telemetry.TokenUsage{Prompt: &input, Completion: &output, Total: input + output, Model: traceString(r.ModelID), Provider: traceString(r.ModelProvider)}
	if usage, ok := msg.Progress.Metadata["usage"].(map[string]any); ok {
		if ttft, ok := usage["time_to_first_token"].(float64); ok {
			out.FirstToken = &ttft
		}
		if duration, ok := usage["time_to_generate"].(float64); ok {
			out.Generate = &duration
		}
	}
	return out, nil
}

func (s *Store) EnterpriseNames(ctx context.Context, sc telemetry.Scope) (app, workspace string, err error) {
	row, err := sqlc.New(s.Pool).TraceDisplayNames(ctx, sqlc.TraceDisplayNamesParams{Tenant: sc.Tenant, App: sc.App})
	if err != nil {
		return "", "", enterpriseSourceError(missing(err, domain.ErrTraceSource))
	}
	return row.AppName, row.WorkspaceName, nil
}

func (s *Store) EnterpriseEmbeddings(ctx context.Context, tenant string, ids []string) (map[string]telemetry.EmbeddingModel, error) {
	rows, err := sqlc.New(s.Pool).TraceEmbeddingModels(ctx, sqlc.TraceEmbeddingModelsParams{Tenant: tenant, Ids: ids})
	if err != nil {
		return nil, err
	}
	out := make(map[string]telemetry.EmbeddingModel, len(rows))
	for _, r := range rows {
		out[r.Dataset] = telemetry.EmbeddingModel{Model: r.Model, Provider: r.Provider}
	}
	return out, nil
}
