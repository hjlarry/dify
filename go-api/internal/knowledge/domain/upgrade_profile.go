package domain

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type UpgradeIntent struct{ Plugin, Provider, Model string }

func (m UpgradeIntent) Object() Object {
	return Object{"pluginId": m.Plugin, "provider": m.Provider, "model": m.Model}
}

type UpgradeModels struct{ Embedding, Rerank, Reasoning UpgradeIntent }

func (models UpgradeModels) Matches(configuration Object) bool {
	retrieval, _ := configuration["retrieval"].(Object)
	rerank, _ := retrieval["rerank"].(Object)
	matches := func(actual any, want UpgradeIntent) bool {
		m, _ := actual.(Object)
		return m["pluginId"] == want.Plugin && m["provider"] == want.Provider && m["model"] == want.Model
	}
	return matches(configuration["embedding"], models.Embedding) && matches(rerank["model"], models.Rerank) && matches(retrieval["reasoningModel"], models.Reasoning)
}

var upgradeIcon = regexp.MustCompile(`^(?:builtin:)?[+a-z0-9_-]{1,64}$`)

func UpgradeIcon(icon Object) any {
	if name := Text(icon["icon"]); upgradeIcon.MatchString(name) {
		return name
	}
	return nil
}

func upgradeTruthy(raw any) bool {
	switch v := raw.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case int:
		return v != 0
	case float64:
		return v != 0
	case json.Number:
		f, err := v.Float64()
		return err == nil && f != 0
	case []any:
		return len(v) != 0
	case Object:
		return len(v) != 0
	}
	return true
}

func upgradeNumber(raw any, integer bool) (float64, bool) {
	switch v := raw.(type) {
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	case int:
		return float64(v), true
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case json.Number:
		f, e := v.Float64()
		return f, e == nil
	case string:
		if integer {
			if strings.Contains(v, ".") {
				return 0, false
			}
			n, e := pyjson.InputInteger(v)
			return float64(n), e == nil
		}
		f, e := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, e == nil && !math.IsInf(f, 0) && !math.IsNaN(f)
	}
	return 0, false
}

// The click-time retrieval settings remain untouched in config_snapshot.
// The new space always uses fast mode and an enabled reranker.
func (m UpgradeModels) Configuration(legacy Object) (Object, error) {
	conflict := func() error { return UpgradeConflict("Legacy retrieval settings cannot be upgraded") }
	top := 4
	if raw := legacy["top_k"]; upgradeTruthy(raw) {
		v, ok := upgradeNumber(raw, true)
		if !ok {
			return nil, conflict()
		}
		top = int(min(100, max(1, v)))
	}
	enabled := upgradeTruthy(legacy["score_threshold_enabled"])
	var threshold any
	if enabled {
		v, ok := upgradeNumber(legacy["score_threshold"], false)
		if !ok || v < 0 || v > 1 {
			return nil, conflict()
		}
		threshold = v
	}
	return Object{"embedding": m.Embedding.Object(), "retrieval": Object{
		"defaultMode": "fast", "topK": top, "reasoningModel": m.Reasoning.Object(),
		"rerank":         Object{"enabled": true, "model": m.Rerank.Object()},
		"scoreThreshold": Object{"enabled": enabled, "stage": "mode-final", "value": threshold},
	}}, nil
}
