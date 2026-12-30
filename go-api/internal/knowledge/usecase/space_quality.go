package usecase

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"maps"
	"strings"
)

func trimQuality(row domain.Object, fields ...string) {
	for _, name := range fields {
		if v, ok := row[name].(string); ok {
			row[name] = strings.TrimSpace(v)
		}
	}
}

// Pydantic enforces the raw list limit before trimming and deduplication.
func qualityStrings(row domain.Object, field string) bool {
	values, ok := row[field].([]any)
	if !ok || len(values) > 50 {
		return false
	}
	out := make([]any, 0, len(values))
	seen := map[string]bool{}
	for _, v := range values {
		x, ok := v.(string)
		if !ok {
			return false
		}
		x = strings.TrimSpace(x)
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	row[field] = out
	return true
}
func qualityRequest(operation string, body, raw domain.Object) domain.Object {
	switch operation {
	case "createGoldenQuestion", "updateGoldenQuestion":
		// PATCH always replaces annotation and tags. Omitted evidence fields
		// retain their values, explicit empty strings and arrays clear them.
		out := domain.Object{"question": body["question"], "tags": body["tags"]}
		metadata := domain.Object{"annotation": body["annotation"]}
		for field, wire := range map[string]string{"evidence_text": "evidenceText", "match_policy": "matchPolicy", "expected_evidence_ids": "expectedEvidenceIds"} {
			if _, named := raw[field]; !named && operation == "updateGoldenQuestion" {
				continue
			}
			if field == "expected_evidence_ids" {
				out[wire] = body[field]
			} else {
				metadata[wire] = body[field]
			}
		}
		if source := body["source_bad_case_id"]; source != nil {
			metadata["sourceBadCaseId"] = source
		}
		out["metadata"] = metadata
		return out
	case "matchGoldenQuestionEvidence":
		out := domain.Object{"minimumSimilarity": body["minimum_similarity"], "topK": body["top_k"]}
		if evidence := body["evidence"]; evidence != nil {
			out["evidenceTexts"] = []any{evidence}
		} else {
			out["nodeIds"] = body["node_ids"]
		}
		return out
	case "bulkImportGoldenQuestions":
		for _, v := range body["rows"].([]any) {
			row := v.(domain.Object)
			row["metadata"] = domain.Object{"evidenceText": row["evidence"], "importSource": "csv"}
		}
		return domain.Object{"rows": body["rows"], "matchPolicy": body["match_policy"], "minimumSimilarity": body["minimum_similarity"]}
	}
	return body
}

func goldenQuestionReply(row domain.Object) domain.Object {
	out := maps.Clone(row)
	meta, _ := row["metadata"].(domain.Object)
	out["annotation"] = productText(meta, "annotation")
	out["evidence_text"] = productText(meta, "evidenceText")
	policy := productText(meta, "matchPolicy")
	if policy != "any" {
		policy = "all"
	}
	out["match_policy"] = policy
	state := productText(meta, "lifecycleStatus")
	if state != "active" && state != "draft" && state != "stale" {
		ids, ok := row["expectedEvidenceIds"]
		if !ok {
			ids = row["expected_evidence_ids"]
		}
		evidence, _ := ids.([]any)
		state = "draft"
		if len(evidence) > 0 {
			state = "active"
		}
	}
	var reason any
	if state == "stale" && meta["staleReason"] == "source-deleted" {
		reason = "source-deleted"
	}
	if state == "active" && meta["sourceAvailability"] == "disabled" {
		state, reason = "paused", "source-disabled"
	}
	out["status"], out["status_reason"] = state, reason
	return out
}
func evidenceMatchReply(call domain.ProductCall, raw domain.Object) (domain.Object, error) {
	body, _ := call.Payload.(domain.Object)
	texts, _ := body["evidenceTexts"].([]any)
	match := domain.Object{"evidence": "", "candidates": []any{}, "matched": false}
	if len(texts) == 0 {
		if rows, ok := raw["resolvedEvidence"]; ok {
			match["candidates"] = rows
		}
		return match, nil
	}
	items, _ := raw["items"].([]any)
	if len(items) != 1 {
		return nil, domain.ErrRetrieval
	}
	first, ok := items[0].(domain.Object)
	if !ok {
		return nil, domain.ErrRetrieval
	}
	match["evidence"] = texts[0]
	for from, to := range map[string]string{"evidenceText": "evidence", "candidates": "candidates", "matched": "matched"} {
		if value, ok := first[from]; ok {
			match[to] = value
		}
	}
	return match, nil
}
