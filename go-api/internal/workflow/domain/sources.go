package domain

import "maps"

// MergeSources deduplicates a document across retrieval events, retaining
// multiple matching segments within one event. KnowledgeFS identifies
// citations by receipt instead, including duplicates in a single event.
func MergeSources(existing, incoming []map[string]any) []map[string]any {
	documents := map[[2]string]bool{}
	receipts := map[string]bool{}
	key := func(item map[string]any) ([2]string, string) {
		dataset, _ := item["dataset_id"].(string)
		doc, _ := item["document_id"].(string)
		citation, _ := item["knowledge_fs_citation"].(map[string]any)
		receipt, _ := citation["id"].(string)
		return [2]string{dataset, doc}, receipt
	}
	merged := make([]map[string]any, 0, len(existing)+len(incoming))
	add := func(item map[string]any) {
		v := maps.Clone(item)
		v["position"] = len(merged) + 1
		merged = append(merged, v)
	}
	for _, item := range existing {
		if item == nil {
			continue
		}
		doc, receipt := key(item)
		if doc[0] != "" && doc[1] != "" {
			documents[doc] = true
		}
		if receipt != "" {
			receipts[receipt] = true
		}
		add(item)
	}
	for _, item := range incoming {
		if item == nil {
			continue
		}
		doc, receipt := key(item)
		if receipt != "" {
			if receipts[receipt] {
				continue
			}
			receipts[receipt] = true
		} else if documents[doc] {
			continue
		}
		add(item)
	}
	return merged
}
