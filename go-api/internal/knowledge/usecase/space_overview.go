package usecase

import (
	"context"
	"fmt"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"strconv"
	"time"
)

func overviewTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05", s)
	}
	return t.UTC(), err
}
func OverviewQuery(model string, raw domain.Object) (map[string]string, error) {
	params, err := ProductQuery(model, raw)
	if err != nil {
		return nil, err
	}
	switch model {
	case "OverviewAttentionListQuery":
		params["includeDismissed"] = params["include_dismissed"]
		delete(params, "include_dismissed")
	case "OverviewActivityListQuery":
		if params["actor_type"] == "system" && params["actor_id"] != "" {
			return nil, domain.ErrProductRequest
		}
		var from time.Time
		for _, key := range []string{"from", "to"} {
			v, ok := params[key+"_at"]
			if !ok {
				continue
			}
			stamp, err := overviewTime(v)
			if err != nil || key == "to" && stamp.Before(from) {
				return nil, domain.ErrProductRequest
			}
			if key == "from" {
				from = stamp
			}
			params[key], _ = productTimestamp(stamp.Format(time.RFC3339Nano))
			delete(params, key+"_at")
		}
		for old, next := range map[string]string{"actor_id": "actorId", "actor_type": "actorType", "resource_type": "resourceType"} {
			if v, ok := params[old]; ok {
				params[next] = v
				delete(params, old)
			}
		}
	}
	return params, nil
}

// The stats endpoint of the external service has no comparison window.
// Pin both reads and the local distinct app count to the same mapping.
func (s *Service) OverviewStats(ctx context.Context, t ProductTarget, query map[string]string) (domain.Object, error) {
	if s.ProductJSON == nil {
		return nil, domain.ErrProductOperation
	}
	g, err := s.productGrant(ctx, t, "getOverviewStats", "")
	if err != nil {
		return nil, err
	}
	raw, err := s.ProductJSON(ctx, g, domain.ProductCall{})
	if err != nil {
		return nil, err
	}
	row, _ := raw.(domain.Object)
	stats, err := productResponse("_BaseStatsReply", row)
	if err != nil || stats["knowledge_space_id"] != g.Space {
		return nil, domain.ErrRetrieval
	}
	t.remote = g.Space
	outcomes, err := s.ReadProduct(ctx, t, "getOverviewQueryOutcomes", "", domain.ProductCall{Query: query}, "OverviewQueryOutcomesResponse")
	if err != nil {
		return nil, err
	}
	subject, err := s.SpaceSubject(ctx, t.Tenant, t.User, t.Control)
	if err != nil {
		return nil, err
	}
	count, err := s.Store.LinkedAppCount(ctx, subject, g.Space)
	if err != nil {
		return nil, err
	}
	return spaceOverviewStats(stats, outcomes, count)
}

func spaceOverviewStats(stats, outcomes domain.Object, linked int64) (domain.Object, error) {
	current := outcomes["current"].(domain.Object)
	previous := outcomes["previous"].(domain.Object)
	base := stats["current"].(domain.Object)
	// Input shapes have already been checked against the pinned replies.
	number := func(n any) float64 { v, _ := strconv.ParseFloat(fmt.Sprint(n), 64); return v }
	now, ok := domain.SpaceRevisionValue(current["query_count"])
	before, valid := domain.SpaceRevisionValue(previous["query_count"])
	if !ok || !valid {
		return nil, domain.ErrRetrieval
	}
	var change, freshness any
	if before != 0 {
		change = float64(now-before) / float64(before)
	}
	if sync, ok := base["latest_source_sync_at"].(string); ok {
		latest, e1 := overviewTime(sync)
		generated, e2 := overviewTime(productText(outcomes, "generated_at"))
		if e1 != nil || e2 != nil {
			return nil, domain.ErrRetrieval
		}
		freshness = max(int64(0), (generated.UnixMicro()-latest.UnixMicro())/1e6)
	}
	return productResponse("KnowledgeFSOverviewStatsResponse", domain.Object{
		"answer_rate": domain.Object{"change_percentage_points": (number(current["answer_rate"]) - number(previous["answer_rate"])) * 100, "value": current["answer_rate"], "previous_value": previous["answer_rate"]},
		"queries":     domain.Object{"change_rate": change, "value": current["query_count"], "previous_value": previous["query_count"]},
		"documents":   base["knowledge_count"], "fresh_source_count": base["fresh_source_count"], "freshness_seconds": freshness,
		"generated_at": outcomes["generated_at"], "knowledge_space_id": stats["knowledge_space_id"], "latest_source_sync_at": base["latest_source_sync_at"],
		"linked_apps": linked, "source_count": base["source_count"], "stale_source_count": base["stale_source_count"], "window": outcomes["window"],
	})
}
