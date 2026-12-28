package domain

type DocumentFilter struct {
	FilterPage
	Sort, Status string
	Fetch        bool
}

func DisplayStatus(status string, paused, enabled, archived bool) string {
	if paused && status != "error" && status != "completed" {
		return "paused"
	}
	switch status {
	case "error":
		return "error"
	case "waiting":
		return "queuing"
	case "parsing", "cleaning", "splitting", "indexing":
		return "indexing"
	case "completed":
		if archived {
			return "archived"
		}
		if !enabled {
			return "disabled"
		}
		return "available"
	}
	return ""
}

func DefaultProcessRule(automatic bool) Object {
	mode, tokens := "custom", 1024
	if automatic {
		mode, tokens = "automatic", 500
	}
	return Object{"mode": mode, "rules": Object{
		"pre_processing_rules": []Object{{"id": "remove_extra_spaces", "enabled": true}, {"id": "remove_urls_emails", "enabled": false}},
		"segmentation":         Object{"delimiter": "\n", "max_tokens": tokens, "chunk_overlap": 50},
	}}
}

func ProcessRuleView(rule Object) Object {
	if rule == nil {
		return nil
	}
	raw := Child(rule["rules"])
	out := Object{"mode": rule["mode"], "rules": nil}
	if raw == nil {
		return out
	}
	rules := Project(raw, Object{"pre_processing_rules": nil, "segmentation": nil, "parent_mode": nil, "subchunk_segmentation": nil})
	for _, key := range []string{"segmentation", "subchunk_segmentation"} {
		if s := Child(raw[key]); s != nil {
			sep := s["separator"]
			if sep == nil {
				sep = s["delimiter"]
			}
			if sep == nil {
				sep = "\n"
			}
			rules[key] = Project(s, Object{"separator": sep, "max_tokens": 0, "chunk_overlap": 0})
		}
	}
	out["rules"] = rules
	return out
}
