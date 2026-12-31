package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func traceFields(raw []byte) (map[string]any, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return map[string]any{}, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var m map[string]any
	if !json.Valid(raw) || d.Decode(&m) != nil {
		return nil, domain.ErrTracePayload
	}
	return m, nil
}

func (s *Store) TraceWorkflowRecord(ctx context.Context, snap domain.TraceSnapshot) (domain.WorkflowTerminal, error) {
	var w domain.WorkflowTerminal
	r, err := sqlc.New(s.Pool).TraceWorkflowRecord(ctx, sqlc.TraceWorkflowRecordParams{
		Tenant: snap.Ref.Tenant, App: snap.Ref.App, Source: snap.Source,
	})
	if err != nil {
		return w, missing(err, domain.ErrTraceSource)
	}
	w = domain.WorkflowTerminal{
		User: r.Actor, Workflow: r.Workflow, Message: r.Message.String(), Status: r.Status, Failure: traceString(r.Error),
		Start: r.CreatedAt.Time, End: r.FinishedAt.Time, MessageStart: r.MessageStarted.Time,
	}
	if !r.FinishedAt.Valid {
		return w, nil
	}
	w.Inputs, err = traceFields([]byte(traceString(r.Inputs)))
	if err != nil {
		return w, err
	}
	w.Outputs, err = traceFields([]byte(traceString(r.Outputs)))
	if err != nil {
		return w, err
	}
	for _, k := range []string{"query", "sys.query"} {
		if text, _ := w.Inputs[k].(string); strings.TrimSpace(text) != "" {
			w.Query = text
			break
		}
	}
	attrs := traceMetadata(snap, w.User, r.ConversationID.String(), r.AppName, r.WorkspaceName)
	attrs["workflow_id"], attrs["workflow_run_id"], attrs["elapsed_time"] = r.Workflow, snap.Source, r.ElapsedTime
	attrs["status"], attrs["version"], attrs["triggered_from"], attrs["total_tokens"] = r.Status, r.Version, r.TriggeredFrom, r.TotalTokens
	attrs["file_list"] = []any{}
	if f := w.Inputs["sys.file"]; f != nil {
		attrs["file_list"] = f
	}
	if r.LogID.Valid {
		attrs["workflow_app_log_id"] = r.LogID.String()
	}
	w.Attributes = attrs
	w.Nodes, err = s.traceNodes(ctx, snap, false)
	return w, err
}

func (s *Store) TracePreviewRecord(ctx context.Context, snap domain.TraceSnapshot) (domain.TraceNode, error) {
	nodes, err := s.traceNodes(ctx, snap, true)
	if err != nil {
		return domain.TraceNode{}, err
	}
	if len(nodes) != 1 {
		return domain.TraceNode{}, domain.ErrTraceSource
	}
	return nodes[0], nil
}

func (s *Store) traceNodes(ctx context.Context, snap domain.TraceSnapshot, preview bool) ([]domain.TraceNode, error) {
	rows, err := sqlc.New(s.Pool).TraceWorkflowNodes(ctx, sqlc.TraceWorkflowNodesParams{
		Tenant: snap.Ref.Tenant, App: snap.Ref.App, Source: snap.Source, Preview: preview,
	})
	if err != nil {
		return nil, err
	}
	nodes := make([]domain.TraceNode, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.Execution] {
			continue
		}
		seen[r.Execution] = true
		n := domain.TraceNode{
			ID: r.Execution, Execution: r.GraphExecution, Index: int64(r.NodeIndex), Elapsed: r.ElapsedTime, Workflow: r.Workflow, Node: r.NodeID, Type: r.NodeType, Title: r.Title, Status: r.Status, Failure: traceString(r.Error),
			Predecessor: traceString(r.PredecessorNodeID), ToolParent: r.Parent, Start: r.CreatedAt.Time, End: r.FinishedAt.Time,
		}
		if preview || !r.FinishedAt.Valid {
			n.End = n.Start.Add(time.Duration(r.ElapsedTime * 1e9)).Round(time.Microsecond)
		}
		n.Metadata, err = traceFields([]byte(traceString(r.ExecutionMetadata)))
		if err != nil {
			return nil, err
		}
		if err = s.traceNodeData(ctx, r, &n); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

// Offloaded fields replace the truncated inline preview. The SQL joins each
// object to its tenant and source execution before its storage key is read.
func (s *Store) traceNodeData(ctx context.Context, r sqlc.TraceWorkflowNodesRow, n *domain.TraceNode) error {
	data := map[string][]byte{
		"inputs": []byte(traceString(r.Inputs)), "process_data": []byte(traceString(r.ProcessData)), "outputs": []byte(traceString(r.Outputs)),
	}
	var files []struct {
		Kind, Key string
		Size      int64
	}
	if err := json.Unmarshal(r.Payloads, &files); err != nil {
		return domain.ErrTracePayload
	}
	for _, f := range files {
		if _, ok := data[f.Kind]; !ok {
			continue
		}
		if f.Key == "" || s.Objects == nil {
			return domain.ErrTracePayload
		}
		full, err := s.Objects.Read(ctx, f.Key, f.Size)
		if err != nil {
			return err
		}
		data[f.Kind] = full
	}
	for k, dest := range map[string]*map[string]any{"inputs": &n.Inputs, "process_data": &n.Process, "outputs": &n.Outputs} {
		value, err := traceFields(data[k])
		if err != nil {
			return err
		}
		*dest = value
	}
	return nil
}
