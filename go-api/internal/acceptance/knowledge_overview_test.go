package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestKnowledgeOverview(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var zero atomic.Bool
	const when = "2026-10-01T12:00:00Z"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		out := object{"knowledgeSpaceId": remote, "generatedAt": when}
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/knowledge-spaces/"+remote+"/overview/") {
		case "stats":
			if len(q) != 0 {
				t.Error(q)
			}
			latest := "2026-10-01T19:59:01.900+08:00"
			if zero.Load() {
				latest = "2026-10-01T12:01:00Z"
			}
			out["current"] = object{"freshSourceCount": 2, "staleSourceCount": 1, "sourceCount": 3, "linkedAppCount": 55, "knowledgeCount": 104, "latestSourceSyncAt": latest}
			out["windows"] = object{"24h": object{"answerRate": 1, "answeredQueryCount": 9, "queryCount": 9, "since": when}}
		case "query-outcomes":
			counts := func(n int, rate float64) object {
				return object{"queryCount": n, "answerRate": rate, "answered": 0, "lowConfidence": 0, "noEvidence": 0}
			}
			out["window"], out["buckets"] = q.Get("window"), []any{}
			out["previousSince"], out["since"] = when, when
			out["current"], out["previous"] = counts(3, 0.75), counts(2, 0.5)
			if zero.Load() {
				out["previous"] = counts(0, 0)
			}
		case "activity":
			if q.Get("actorId") != "abc" || q.Get("actorType") != "member" || q.Get("resourceType") != "query" || q.Get("from") != "2026-01-01T00:00:00Z" || q.Get("to") != "2026-01-01T00:01:00Z" {
				t.Error(q)
			}
			out = object{"items": []any{}, "nextCursor": "after"}
		case "attention":
			if q.Get("limit") != "50" || q.Get("includeDismissed") != "true" {
				t.Error(q)
			}
			out = object{"items": []any{}}
		case "inventory":
			delta := object{"total": 9, "addedLast7d": 3}
			out["graphEntities"], out["graphRelations"] = delta, delta
			out["sourceCategories"] = object{"uploads": 4, "onlineDocuments": 3, "onlineDrives": 2, "crawl": 1}
			out["indexCoverage"] = object{"total": 10, "indexed": 7, "percentage": 70}
		case "health":
			components := object{}
			for _, k := range []string{"index", "ingestion", "profilePublication", "queryAvailability", "sourceFreshness", "workerReadiness"} {
				components[k] = object{"codes": []any{}, "state": "healthy"}
			}
			out["components"], out["state"] = components, "healthy"
		default:
			http.NotFound(w, r)
			t.Error(r.URL)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	pgtest.Exec(t, db, `INSERT INTO app_knowledge_fs_space_joins(tenant_id,control_space_id,app_id,join_type,status)
 VALUES($1,$2,$3,'agent','active'),($1,$2,$3,'workflow','active'),($1,$2,$4,'workflow','revoked')`, d.Tenant, control, uuid.NewString(), uuid.NewString())
	get := func(path string, status int) object {
		t.Helper()
		return d.spaceRequest("", "GET", "spaces/"+control+"/overview/"+path, nil, "", status)
	}
	for _, bad := range []string{"activity?actor_type=system&actor_id=id", "activity?from=2026-10-03&to=2026-10-01", "activity?from_at=x", "attention?limit=101", "stats?window=5d"} {
		get(bad, 400)
	}
	stats := get("stats?window=7d", 200)
	if stats["linked_apps"] != 1.0 || stats["documents"] != 104.0 || stats["window"] != "7d" || stats["freshness_seconds"] != 58.0 || stats["queries"].(object)["change_rate"] != 0.5 || stats["answer_rate"].(object)["change_percentage_points"] != 25.0 {
		t.Fatal(stats)
	}
	zero.Store(true)
	stats = get("stats", 200)
	if stats["freshness_seconds"] != 0.0 || stats["queries"].(object)["change_rate"] != nil || stats["window"] != "24h" {
		t.Fatal(stats)
	}
	if got := get("query-outcomes?window=30d", 200); got["window"] != "30d" {
		t.Fatal(got)
	}
	if got := get("inventory", 200); got["graph_entities"].(object)["added_last_7d"] != 3.0 {
		t.Fatal(got)
	}
	if got := get("health", 200); got["components"].(object)["worker_readiness"].(object)["state"] != "healthy" {
		t.Fatal(got)
	}
	if got := get("activity?actor_id=abc&actor_type=member&from=2026-01-01&to_at=2026-01-01T08:01:00%2B08:00&resource_type=query", 200); got["next_cursor"] != "after" {
		t.Fatal(got)
	}
	get("attention?include_dismissed=1", 200)
}
