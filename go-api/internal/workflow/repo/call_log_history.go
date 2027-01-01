package repo

import (
	"context"
	"math"
	"reflect"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func applyDisplay(d *domain.CallExchange, r sqlc.LogTargetDisplayRow) {
	d.TargetName = domain.CallLogValue(r.Name).(string)
	d.TargetIcon = logIcon(r)
}

func logEvent(kind string, r sqlc.AgentCallMessage) (domain.CallLogEvent, bool) {
	event := domain.CallLogEvent{Sequence: r.Sequence, Role: "subagent", Type: r.Kind, Created: callLogTime(r.CreatedAt)}
	if r.Kind == "supplement" {
		event.Role = "parent"
	}
	if kind != "external" && r.Kind == "progress" && strings.HasPrefix(r.MessageKey, domain.ProgressPrefix) {
		log, ok := domain.ReadProgressLog(r.LogPayload)
		event.Payload = map[string]string{"text": log.Text}
		return event, !ok
	}
	event.Payload = domain.PublicLogValue(r.LogPayload, r.Payload)
	if kind == "external" && r.Kind == "needs_input" {
		event.Type, event.Payload, _ = domain.ExternalLogAction(event.Payload)
	}
	return event, false
}

func historyExchange(r sqlc.PageCallLogsRow, c sqlc.HistoryCallContentsRow, events []sqlc.AgentCallMessage) domain.CallExchange {
	d := domain.CallExchange{CallLogSummary: logSummary(r), Input: domain.PublicLogValue(c.LogInput, c.InputData),
		Output: domain.PublicLogValue(c.LogOutput, c.OutputData), Messages: make([]domain.CallLogEvent, 0, min(len(events), 100)), More: len(events) > 100}
	d.StatusMessage, _ = d.Details.Messages()
	d.Gap = d.Details.InputGap(c.OutputData)
	var partial domain.PartialCallLog
	terminal := optionalValue(c.TerminalMessageSequence)
	recoverOutput := r.TargetKind != "external" && r.Status == "failed" && d.Output == nil && terminal > 0
	replay := domain.NewProgressLog()
	for _, row := range events {
		if recoverOutput && row.Sequence <= terminal && row.Kind == "progress" && strings.HasPrefix(row.MessageKey, domain.ProgressPrefix) {
			partial.Append(row.Sequence, row.LogPayload)
		}
		if len(d.Messages) >= 100 {
			continue
		}
		event, legacy := logEvent(r.TargetKind, row)
		if legacy && replay.Remaining > 0 {
			replay = replay.Replay(row.LogPayload)
			event.Payload = map[string]string{"text": replay.Text}
		}
		d.Messages = append(d.Messages, event)
		d.Next = event.Sequence
	}
	if recoverOutput {
		applyPartial(&d, partial)
	}
	return d
}

// Message history exposes direct handoffs from the current actor's turns.
// Unlike console log navigation, it conveys no child, usage or trace authority.
func (s Runs) MessageCalls(ctx context.Context, p domain.Principal, conversation string, messages []string) (map[string][]domain.CallExchange, error) {
	if !p.Valid() || uuid.Validate(conversation) != nil {
		return nil, domain.ErrNoRun
	}
	out := map[string][]domain.CallExchange{}
	if len(messages) == 0 {
		return out, nil
	}
	byRoot := map[string]string{}
	roots := make([]string, len(messages))
	for i, id := range messages {
		if uuid.Validate(id) != nil {
			return nil, domain.ErrNoRun
		}
		roots[i] = domain.AgentMessageLaunch(p.App, id)
		byRoot[roots[i]] = id
	}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		parents, err := q.HistoryMessageRoots(ctx, sqlc.HistoryMessageRootsParams{Tenant: p.Tenant, App: p.App, Conversation: conversation, Actor: p.User, Kind: p.StoredRole(), Roots: roots})
		if err != nil || len(parents) == 0 {
			return err
		}
		rows, err := q.PageCallLogs(ctx, sqlc.PageCallLogsParams{Tenant: p.Tenant, Parents: parents, FetchCount: math.MaxInt32})
		if err != nil || len(rows) == 0 {
			return err
		}
		ids := make([]string, len(rows))
		var targets []string
		for i, row := range rows {
			ids[i] = row.CallID
			if row.TargetKind == "dify" && row.Status != "not_executed" {
				targets = append(targets, row.Target)
			}
		}
		contents, err := q.HistoryCallContents(ctx, sqlc.HistoryCallContentsParams{Tenant: p.Tenant, Ids: ids})
		if err != nil {
			return err
		}
		events, err := q.HistoryCallMessages(ctx, sqlc.HistoryCallMessagesParams{Tenant: p.Tenant, Ids: ids})
		if err != nil {
			return err
		}
		displays, err := q.LogTargetDisplay(ctx, sqlc.LogTargetDisplayParams{Tenant: p.Tenant, Agents: targets})
		if err != nil {
			return err
		}
		data := make(map[string]sqlc.HistoryCallContentsRow, len(contents))
		for _, item := range contents {
			data[item.ID] = item
		}
		messages := map[string][]sqlc.AgentCallMessage{}
		for _, event := range events {
			id := event.CallID.String()
			messages[id] = append(messages[id], event)
		}
		names := map[string]sqlc.LogTargetDisplayRow{}
		for _, d := range displays {
			names[d.Agent] = d
		}
		for _, row := range rows {
			exchange := historyExchange(row, data[row.CallID], messages[row.CallID])
			if display, ok := names[row.Target]; ok && row.TargetKind == "dify" && row.Status != "not_executed" {
				applyDisplay(&exchange, display)
			}
			id := byRoot[row.Parent]
			out[id] = append(out[id], exchange)
		}
		return nil
	})
	return out, err
}

// MessageCallChanges reads one consistent page of changed direct calls for
// the owning turn. No caller links, nested calls or console grants are read.
func (s Runs) MessageCallChanges(ctx context.Context, p domain.Principal, conversation, message string, previous map[string]domain.CallCursor) ([]domain.CallThinking, error) {
	if !p.Valid() || uuid.Validate(conversation) != nil || uuid.Validate(message) != nil {
		return nil, domain.ErrNoRun
	}
	root := domain.AgentMessageLaunch(p.App, message)
	var changes []domain.CallThinking
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		roots, err := q.HistoryMessageRoots(ctx, sqlc.HistoryMessageRootsParams{Tenant: p.Tenant, App: p.App, Conversation: conversation, Actor: p.User, Kind: p.StoredRole(), Roots: []string{root}})
		if err != nil || len(roots) == 0 {
			return err
		}
		// Like history, omit the original title of a continued temporary task.
		rows, err := q.PageCallLogs(ctx, sqlc.PageCallLogsParams{Tenant: p.Tenant, Parents: roots, FetchCount: 200})
		if err != nil {
			return err
		}
		for _, row := range rows {
			summary := logSummary(row)
			old, ok := previous[summary.ID]
			if ok && old.Next == summary.Last && reflect.DeepEqual(old.Summary, summary) {
				continue
			}
			d := domain.CallThinking{CallExchange: domain.CallExchange{CallLogSummary: summary}}
			content, err := readCallExchange(ctx, q, p.Tenant, root, row.Parent, &d.CallExchange, domain.CallLogQuery{Sequence: old.Next, Limit: 100})
			if err != nil {
				return err
			}
			files, err := logDeliveryMetadata(ctx, q, p.Tenant, root, row.Parent, row.CallID)
			if err != nil {
				return err
			}
			ordered := domain.OrderedCallFiles(files, content.OutputFileSlots)
			d.Files = make([]domain.ThinkingFile, len(ordered))
			for i, file := range ordered {
				d.Files[i].CallFileInfo = file.CallFileInfo
				if file.Source != "" {
					d.Files[i].Source = &file.Source
				}
			}
			changes = append(changes, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return changes, nil
}
