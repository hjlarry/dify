package repo

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) StatisticMode(ctx context.Context, sc domain.Scope) (string, error) {
	mode, err := sqlc.New(s.Pool).ConsoleAppMode(ctx, sqlc.ConsoleAppModeParams{Tenant: sc.Tenant, App: sc.App})
	return mode, missing(err, domain.ErrConsoleApp)
}

func (s *Store) Statistics(ctx context.Context, sc domain.Scope, metric string, dates domain.StatisticRange) ([]domain.StatisticDay, error) {
	q := sqlc.New(s.Pool)
	start := pgtype.Timestamp{Time: dates.Start, Valid: !dates.Start.IsZero()}
	end := pgtype.Timestamp{Time: dates.End, Valid: !dates.End.IsZero()}
	var days []domain.StatisticDay
	switch {
	case strings.HasPrefix(metric, "workflow/"):
		rows, err := q.DailyWorkflowStatistics(ctx, sqlc.DailyWorkflowStatisticsParams{Metric: metric, Zone: dates.Zone, Tenant: sc.Tenant, App: sc.App, StartAt: start, EndAt: end})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			days = append(days, domain.StatisticDay{Day: r.Day, Count: r.Runs, Unique: r.Terminals, Tokens: r.Tokens})
		}
	case metric == "user-satisfaction-rate":
		rows, err := q.DailyFeedbackStatistics(ctx, sqlc.DailyFeedbackStatisticsParams{Zone: dates.Zone, App: sc.App, StartAt: start, EndAt: end})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			days = append(days, domain.StatisticDay{Day: r.Day, Count: r.Messages, Likes: r.Likes})
		}
	case metric == "average-session-interactions":
		rows, err := q.DailySessionInteractions(ctx, sqlc.DailySessionInteractionsParams{Zone: dates.Zone, App: sc.App, StartAt: start, EndAt: end})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			days = append(days, domain.StatisticDay{Day: r.Day, Count: r.Messages, Unique: r.Sessions})
		}
	default:
		rows, err := q.DailyMessageStatistics(ctx, sqlc.DailyMessageStatisticsParams{Zone: dates.Zone, Metric: metric, App: sc.App, StartAt: start, EndAt: end})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			days = append(days, domain.StatisticDay{Day: r.Day, Count: r.Messages, Unique: r.UniqueCount, Tokens: r.Tokens, Price: r.Price, TPS: r.Tps})
		}
	}
	return days, nil
}

func (s *Store) AgentStatistics(ctx context.Context, sc domain.Scope, f domain.LogSource, dates domain.StatisticRange) ([]domain.AgentStatisticDay, error) {
	rows, err := sqlc.New(s.Pool).AgentStatistics(ctx, sqlc.AgentStatisticsParams{
		Tenant: sc.Tenant, App: sc.App, Agent: sc.Agent, Zone: dates.Zone,
		StartAt:   pgtype.Timestamp{Time: dates.Start, Valid: !dates.Start.IsZero()},
		EndAt:     pgtype.Timestamp{Time: dates.End, Valid: !dates.End.IsZero()},
		WebSource: f.Kind != "workflow" && (!f.Direct || f.App == sc.App), Invoke: f.Invoke,
		SplitCallers: f.Direct || f.Caller != "", Direct: f.Direct, Callers: f.Callers,
		WorkflowSource: f.Kind != "webapp", SourceApp: f.App, Workflow: f.Workflow, Release: f.Version, Node: f.Node,
	})
	if err != nil {
		return nil, err
	}
	days := make([]domain.AgentStatisticDay, len(rows))
	for i, r := range rows {
		days[i] = domain.AgentStatisticDay{Day: r.Day, Messages: r.Messages, Sessions: r.Sessions, Users: r.Users, Tokens: r.Tokens, Price: r.Price, Latency: r.Latency, Answers: r.Answers, Likes: r.Likes}
	}
	return days, nil
}
