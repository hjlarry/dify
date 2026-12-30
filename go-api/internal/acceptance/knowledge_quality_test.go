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

func TestKnowledgeQuality(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	const created = "2026-12-12T14:00:00Z"
	id, trace, bad, replay, ev := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		var raw object
		if r.Method == "POST" || r.Method == "PATCH" {
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				t.Error(err)
				return
			}
		}
		q := r.URL.Query()
		golden := object{"id": id, "createdAt": created, "updatedAt": created, "question": "q", "tags": []any{}, "expectedEvidenceIds": []string{"node"}, "metadata": object{"annotation": "ok", "sourceAvailability": "disabled", "matchPolicy": "any"}}
		report := object{"id": bad, "query": "bad question", "reason": "because", "status": "open", "tags": []string{}, "revision": 1, "createdAt": created, "updatedAt": created}
		run := object{"id": replay, "knowledgeSpaceId": remote, "attempt": 0, "revision": 1, "state": "queued", "items": []any{}, "mode": "fast", "createdAt": created, "updatedAt": created,
			"summary":    object{"completed": 0, "failed": 0, "hitRate": 0, "passed": 0, "total": 1},
			"provenance": object{"projection": object{"projectionVersion": 1}, "retrieval": object{"profileRevision": 2, "reasoningModel": "m"}}}
		page := func(row object) object { return object{"items": []object{row}, "nextCursor": "more"} }
		candidate := object{"documentAssetId": "d", "nodeId": "node", "score": 0.9, "sectionPath": []string{}, "text": "quote"}
		var out object
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/knowledge-spaces/"+remote) {
		case "GET /golden-questions":
			if q.Get("limit") != "12" {
				t.Error(q)
			}
			out = page(golden)
		case "POST /golden-questions":
			if raw["question"] != "q" || raw["metadata"].(object)["matchPolicy"] != "all" || len(raw["expectedEvidenceIds"].([]any)) != 1 {
				t.Error(raw)
			}
			out = golden
			w.WriteHeader(201)
		case "PATCH /golden-questions/" + id:
			if len(raw["metadata"].(object)) != 1 || raw["expectedEvidenceIds"] != nil {
				t.Error(raw)
			}
			out = golden
		case "DELETE /golden-questions/" + id:
			w.WriteHeader(204)
			return
		case "POST /golden-questions/evidence-matches":
			if raw["nodeIds"] != nil {
				out = object{"resolvedEvidence": []any{candidate}}
			} else {
				if raw["evidenceTexts"].([]any)[0] != "quote" {
					t.Error(raw)
				}
				out = object{"items": []any{object{"matched": true, "candidates": []any{candidate}}}}
			}
		case "POST /golden-questions/bulk-import":
			if raw["matchPolicy"] != "all" || raw["rows"].([]any)[0].(object)["metadata"].(object)["importSource"] != "csv" {
				t.Error(raw)
			}
			w.WriteHeader(201)
			out = object{"activeCount": 0, "draftCount": 1, "items": []any{object{"questionId": id, "rowIndex": 0, "status": "draft"}}}
		case "GET /quality/bad-cases":
			out = page(report)
		case "GET /quality/bad-cases/" + bad:
			out = report
		case "GET /quality/bad-cases/" + bad + "/trace-reference":
			out = object{"traceId": trace}
		case "POST /quality/bad-cases":
			if raw["traceId"] != trace || raw["reason"] != "because" {
				t.Error(raw)
			}
			w.WriteHeader(201)
			out = report
		case "PATCH /quality/bad-cases/" + bad:
			if raw["expectedRevision"] != 1.0 || raw["status"] != "fixed" {
				t.Error(raw)
			}
			report["status"] = "fixed"
			out = report
		case "GET /quality/replay-runs":
			if q.Get("limit") != "20" || q.Get("state") != "queued" {
				t.Error(q)
			}
			out = page(run)
		case "GET /quality/replay-runs/" + replay:
			if q.Get("evidenceItemId") != ev {
				t.Error(q)
			}
			out = run
		case "POST /quality/replay-runs":
			if r.Header.Get("Idempotency-Key") != "quality-01" || raw["goldenQuestionIds"].([]any)[0] != id {
				t.Error(raw)
			}
			w.WriteHeader(202)
			out = run
		default:
			t.Error(r.Method, r.URL)
			http.NotFound(w, r)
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
	root := "spaces/" + control
	g, b, r := root+"/golden-questions", root+"/quality/bad-cases", root+"/quality/replay-runs"
	do := func(method, path string, raw any, want int) object {
		t.Helper()
		return d.spaceRequest("", method, path, raw, "", want)
	}

	do("POST", g, object{"question": " "}, 400)
	do("POST", g+"/evidence-matches", object{"evidence": "two", "node_ids": []string{"also"}}, 400)
	do("POST", g+"/bulk-import", object{"rows": []any{object{"question": "ok", "evidence": " "}}}, 400)
	do("GET", r+"/"+replay+"?evidence_item_id=bad", nil, 400)
	do("POST", r, object{"selection": "all-active"}, 400)
	d.spaceHTTP("", "POST", r, object{"selection": "all-active", "golden_question_ids": []string{id}}, "quality-01", 400)
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}
	if row := do("POST", g, object{"question": " q ", "expected_evidence_ids": []string{"node", " node"}}, 201); row["status"] != "paused" || row["status_reason"] != "source-disabled" {
		t.Fatal(row)
	}
	do("PATCH", g+"/"+id, object{"question": "renamed"}, 200)
	if row := do("GET", g+"?limit=12", nil, 200)["data"].([]any)[0].(object); row["annotation"] != "ok" || row["match_policy"] != "any" {
		t.Fatal(row)
	}
	if row := do("POST", g+"/evidence-matches", object{"evidence": "quote"}, 200); row["matched"] != true || row["evidence"] != "quote" {
		t.Fatal(row)
	}
	if row := do("POST", g+"/evidence-matches", object{"node_ids": []string{"node"}}, 200); row["matched"] != false || row["candidates"].([]any)[0].(object)["node_id"] != "node" {
		t.Fatal(row)
	}
	do("POST", g+"/bulk-import", object{"rows": []any{object{"question": "q", "evidence": "quote"}}}, 201)
	do("DELETE", g+"/"+id, nil, 204)
	if row := do("POST", b, object{"trace_id": trace, "reason": " because "}, 201); row["question"] != "bad question" {
		t.Fatal(row)
	}
	do("GET", b, nil, 200)
	do("GET", b+"/"+bad, nil, 200)
	if row := do("GET", b+"/"+bad+"/trace-reference", nil, 200); row["trace_id"] != trace {
		t.Fatal(row)
	}
	do("PATCH", b+"/"+bad, object{"expected_revision": 1, "status": "fixed"}, 200)
	d.spaceRequest("", "POST", r, object{"golden_question_ids": []string{id}}, "quality-01", 202)
	do("GET", r+"?state=queued", nil, 200)
	if row := do("GET", r+"/"+replay+"?evidence_item_id="+strings.ToUpper(ev), nil, 200); row["provenance"].(object)["retrieval"].(object)["profile_revision"] != 2.0 {
		t.Fatal(row)
	}
}
