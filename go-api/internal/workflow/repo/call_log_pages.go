package repo

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func logUUID(id pgtype.UUID) *string {
	if !id.Valid {
		return nil
	}
	value := id.String()
	return &value
}

func logSummary(r sqlc.PageCallLogsRow) domain.CallLogSummary {
	status := domain.CallLogStatus{
		Lifecycle: r.Status, Reason: domain.LogReason(r.TerminalReason), State: domain.LogReason(r.LastExecutionState),
		WaitReason: domain.LogReason(r.WaitEndedReason), StopReason: domain.LogReason(r.StopRequestedReason), StopSource: domain.LogReason(r.StopConfirmedSource),
		Deadline: callLogTime(r.DeadlineAt), WaitEnded: callLogTime(r.WaitEndedAt), StopRequested: callLogTime(r.StopRequestedAt),
		CancelDispatched: callLogTime(r.CancelDispatchedAt), StopConfirmed: callLogTime(r.StopConfirmedAt), Terminal: callLogTime(r.TerminalAt),
	}
	summary := domain.CallLogSummary{ID: r.CallID, TargetKind: r.TargetKind, Target: r.Target, Context: logUUID(r.ContextID),
		Previous: logUUID(r.PreviousCallID), Created: callLogTime(r.CreatedAt), Last: r.LastSequence, Status: r.Status, Details: status, Reply: status.Reply(r.Received)}
	if r.TargetKind == "temporary" {
		summary.TaskName = optionalValue(r.TaskName)
		if summary.TaskName == "" {
			summary.TaskTitle = domain.CallTaskTitle(r.OriginalInput)
		}
	}
	return summary
}

func callUsage(ctx context.Context, q *sqlc.Queries, tenant, call, kind, execution string) (*domain.CallUsage, error) {
	id, err := uuid.Parse(execution)
	if err != nil {
		return nil, nil
	}
	row, err := q.NativeLogUsage(ctx, sqlc.NativeLogUsageParams{Tenant: tenant, CallID: call, Execution: id.String()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(tenant + ":" + kind + ":" + id.String()))
	u := &domain.CallUsage{ID: fmt.Sprintf("%x", digest), Source: kind, Prompt: row.PromptTokens, Completion: row.CompletionTokens, Total: row.TotalTokens, Currency: row.Currency}
	if row.Cost != "" {
		u.Cost = &row.Cost
	}
	return u, nil
}

func (s Runs) InspectCalls(ctx context.Context, o domain.CallLogOrigin, filter domain.CallLogQuery) (domain.CallInspection, error) {
	var result domain.CallInspection
	if filter.Limit < 1 || filter.Limit > 100 || filter.Sequence < 0 {
		return result, domain.ErrNoRun
	}
	err := s.callLogSnapshot(ctx, o.Principal, func(q *sqlc.Queries) error {
		sel, err := selectLog(ctx, q, o)
		if err != nil {
			return err
		}
		result.Target = sel.target
		if t := sel.target; t != nil {
			t.Usage, err = callUsage(ctx, q, o.Tenant, t.Message, "dify", t.Execution)
			if err != nil {
				return err
			}
		}
		param := sqlc.PageCallLogsParams{Tenant: o.Tenant, Root: sel.root, Parents: sel.parents, Selected: filter.Call, FetchCount: int32(filter.Limit + 1)}
		if filter.Call != "" {
			if uuid.Validate(filter.Call) != nil {
				return domain.ErrNoRun
			}
			rows, err := q.PageCallLogs(ctx, param)
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return domain.ErrNoRun
			}
			result.Detail, err = callLogDetail(ctx, q, o, sel, rows[0], filter)
			return err
		}
		page := &domain.CallLogPage{Items: []domain.CallLogSummary{}}
		result.Page = page
		if target := sel.target; target != nil {
			result.CallerOwner, err = linkOwner(ctx, q, sqlc.LogLinkOwnerParams{Tenant: o.Tenant, Caller: true, Linked: target.Message, Target: target.Agent, Conversation: target.Conversation})
			if err != nil {
				return err
			}
		}
		if len(sel.parents) == 0 {
			return nil
		}
		if err := sel.validate(ctx, q, o); err != nil {
			return err
		}
		if filter.After != "" {
			if _, err := sel.owner(ctx, q, o.Tenant, filter.After); err != nil {
				return err
			}
			param.AfterID = filter.After
		}
		param.Historical = filter.Historical
		rows, err := q.PageCallLogs(ctx, param)
		if err != nil {
			return err
		}
		for _, row := range rows[:min(len(rows), filter.Limit)] {
			page.Items = append(page.Items, logSummary(row))
		}
		if len(rows) > filter.Limit {
			page.Next = &page.Items[filter.Limit-1].ID
		}
		return nil
	})
	return result, err
}

func callLogDetail(ctx context.Context, q *sqlc.Queries, o domain.CallLogOrigin, sel logSelection, r sqlc.PageCallLogsRow, filter domain.CallLogQuery) (*domain.CallLogDetail, error) {
	content, err := q.LogCallContents(ctx, sqlc.LogCallContentsParams{Tenant: o.Tenant, Root: sel.root, Parent: r.Parent, CallID: r.CallID})
	if err != nil {
		return nil, err
	}
	detail := &domain.CallLogDetail{CallLogSummary: logSummary(r), Input: domain.PublicLogValue(content.LogInput, content.InputData),
		Output: domain.PublicLogValue(content.LogOutput, content.OutputData), Next: filter.Sequence}
	detail.StatusMessage, detail.ErrorMessage = detail.Details.Messages()
	detail.Gap = detail.Details.InputGap(content.OutputData)
	detail.Usage, err = callUsage(ctx, q, o.Tenant, r.CallID, r.TargetKind, optionalValue(content.ExecutionRef))
	if err != nil {
		return nil, err
	}
	if r.TargetKind == "dify" && r.Status != "not_executed" {
		display, err := q.LogTargetDisplay(ctx, sqlc.LogTargetDisplayParams{Tenant: o.Tenant, Agent: r.Target})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			detail.TargetName = domain.CallLogValue(display.Name).(string)
			detail.TargetIcon = logIcon(display)
		}
	}
	err = logEvents(ctx, q, o.Tenant, detail, filter, optionalValue(content.TerminalMessageSequence))
	if err != nil {
		return nil, err
	}
	files, err := logFiles(ctx, q, o, sel, r.Parent, r.CallID)
	if err != nil {
		return nil, err
	}
	detail.Files = domain.OrderedCallFiles(files, content.OutputFileSlots)
	if detail.Previous != nil {
		detail.PreviousOwner, err = linkOwner(ctx, q, sqlc.LogLinkOwnerParams{Tenant: o.Tenant, Selected: r.CallID, CurrentParent: r.Parent, Linked: *detail.Previous})
		if err != nil {
			return nil, err
		}
	}
	detail.TraceOwner, err = callTrace(ctx, q, o.Tenant, r.Parent, r.CallID)
	if err != nil {
		return nil, err
	}
	return detail, nil
}

var iconBackground = regexp.MustCompile("^#[0-9A-Fa-f]{6}$")

func logIcon(row sqlc.LogTargetDisplayRow) *domain.CallTargetIcon {
	value := optionalValue(row.Icon)
	if value == "" {
		return nil
	}
	icon := &domain.CallTargetIcon{Type: optionalValue(row.IconType)}
	switch icon.Type {
	case "emoji":
		value = domain.CallLogValue(value).(string)
		if iconBackground.MatchString(optionalValue(row.IconBackground)) {
			icon.Background = row.IconBackground
		}
	case "link":
		if value = domain.CallLogURL(value, false); value == "" {
			return nil
		}
	case "image":
		if uuid.Validate(value) != nil {
			return nil
		}
	default:
		return nil
	}
	icon.Icon = &value
	return icon
}

func logFiles(ctx context.Context, q *sqlc.Queries, o domain.CallLogOrigin, sel logSelection, parent, call string) ([]domain.CallLogFile, error) {
	rows, err := q.DeliveredCallFiles(ctx, sqlc.DeliveredCallFilesParams{Launch: parent, Root: sel.root, Tenant: o.Tenant, Ids: []string{call}})
	if err != nil {
		return nil, err
	}
	files := make([]domain.CallLogFile, len(rows))
	if len(rows) == 0 {
		return files, nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.FileID.String()
	}
	allowed, err := q.CallLogDeliveries(ctx, sqlc.CallLogDeliveriesParams{Tenant: o.Tenant, Account: o.User, Root: sel.root, Parent: parent, CallID: call, Files: ids})
	if err != nil {
		return nil, err
	}
	keys := make(map[string]string, len(allowed))
	for _, a := range allowed {
		keys[a.ID] = a.ObjectKey
	}
	for i, r := range rows {
		f := domain.CallLogFile{ID: ids[i], Reference: engine.FileReference(ids[i]), Name: domain.CallLogValue(r.Name).(string), MIME: r.MimeType, Size: r.Size, Availability: "permission_denied"}
		if key, ok := keys[f.ID]; ok {
			if key == "" {
				f.Availability = "deleted"
			} else {
				f.Key = key
				f.Source = domain.CallLogURL(optionalValue(r.SourceUrl), true)
			}
		}
		files[i] = f
	}
	return files, nil
}

func logEvents(ctx context.Context, q *sqlc.Queries, tenant string, d *domain.CallLogDetail, filter domain.CallLogQuery, terminal int32) error {
	rows, err := q.AgentCallMessagePage(ctx, sqlc.AgentCallMessagePageParams{Tenant: tenant, CallID: d.ID, CursorSeq: filter.Sequence, PageSize: int32(filter.Limit + 1)})
	if err != nil {
		return err
	}
	d.More = len(rows) > filter.Limit
	rows = rows[:min(len(rows), filter.Limit)]
	d.Messages = make([]domain.CallLogEvent, len(rows))
	// Replay only the prefix required to repair legacy deltas on this page.
	// A failed call may also need its final public prefix as partial output.
	repair := map[int32]int{}
	var through int32
	for i, r := range rows {
		event := domain.CallLogEvent{Sequence: r.Sequence, Role: "subagent", Type: r.Kind, Created: callLogTime(r.CreatedAt)}
		if r.Kind == "supplement" {
			event.Role = "parent"
		}
		if r.Kind == "progress" && strings.HasPrefix(r.MessageKey, domain.ProgressPrefix) {
			log, ok := domain.ReadProgressLog(r.LogPayload)
			if !ok {
				repair[r.Sequence] = i
				through = r.Sequence
			}
			event.Payload = map[string]string{"text": log.Text}
		} else {
			event.Payload = domain.PublicLogValue(r.LogPayload, r.Payload)
		}
		d.Messages[i] = event
		d.Next = r.Sequence
	}
	if d.Status != "failed" || d.Output != nil {
		terminal = 0
	}
	if through == 0 && terminal == 0 {
		return nil
	}
	var partial domain.PartialCallLog
	state := domain.NewProgressLog()
	args := sqlc.CallProgressHistoryParams{Tenant: tenant, CallID: d.ID, Through: max(through, terminal)}
	for (args.AfterSeq < through && state.Remaining > 0) || (args.AfterSeq < terminal && !partial.Full()) {
		batch, err := q.CallProgressHistory(ctx, args)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for _, e := range batch {
			args.AfterSeq = e.Sequence
			if e.Sequence <= terminal {
				partial.Append(e.Sequence, e.LogPayload)
			}
			if e.Sequence <= through && state.Remaining > 0 {
				state = state.Replay(e.LogPayload)
				if i, ok := repair[e.Sequence]; ok {
					d.Messages[i].Payload = map[string]string{"text": state.Text}
				}
			}
		}
	}
	if terminal > 0 {
		output, hidden := partial.Result()
		d.Output = output
		for i, e := range d.Messages {
			if hidden[e.Sequence] {
				d.Messages[i].Payload = map[string]string{"text": "[redacted]"}
			}
		}
	}
	return nil
}

func (s Runs) LogBranch(ctx context.Context, o domain.CallLogOrigin) ([]domain.CallLogUsage, *domain.NativeLogTarget, error) {
	var calls []domain.CallLogUsage
	var target *domain.NativeLogTarget
	err := s.callLogSnapshot(ctx, o.Principal, func(q *sqlc.Queries) error {
		sel, err := selectLog(ctx, q, o)
		if err != nil {
			return err
		}
		if err = sel.validate(ctx, q, o); err != nil {
			return err
		}
		target = sel.target
		if target != nil {
			target.Usage, err = callUsage(ctx, q, o.Tenant, target.Message, "dify", target.Execution)
			if err != nil {
				return err
			}
		}
		if len(sel.parents) == 0 {
			return nil
		}
		params := sqlc.CallBranchUsageParams{Tenant: o.Tenant, Root: sel.root, Parents: sel.parents}
		for {
			rows, err := q.CallBranchUsage(ctx, params)
			if err != nil {
				return err
			}
			for _, r := range rows {
				fact := domain.CallLogUsage{ID: r.CallID, Reported: r.Reported, Total: r.Total, Cost: r.Cost, Currency: r.Currency, Status: r.Status}
				if id, err := uuid.Parse(optionalValue(r.ExecutionRef)); err == nil {
					fact.Execution = r.TargetKind + ":" + id.String()
				}
				if r.Nested {
					fact.ChildAgent = r.Target
				}
				calls = append(calls, fact)
			}
			if len(rows) < 100 {
				return nil
			}
			params.AfterID = rows[len(rows)-1].CallID
		}
	})
	return calls, target, err
}
