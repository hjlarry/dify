package domain

import (
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestLegacySearchSettings(t *testing.T) {
	d := Direct{Values: engine.Fields{"name": "x\ny"}}
	d.Origin, d.Model, d.Provider = "debugger", "chat", "demo"
	d.Config.Agent = json.RawMessage(`{"enabled":true,"tools":[{"dataset":{"enabled":true,"id":"old"}}]}`)
	d.Config.Datasets = json.RawMessage(`{"retrieval_model":"single","metadata_filtering_mode":"manual","metadata_filtering_conditions":{"conditions":[{"name":"tag","comparison_operator":"is","value":" {{name}} {{other}} "}]}}`)
	r, err := d.Search("chat")
	if err != nil || r.RetrieverFrom != "dev" || r.Model == nil || r.Model.Name != "chat" || len(r.Datasets) != 1 || r.Datasets[0] != "old" || r.Filter.Conditions[0].Value != "x y {{other}}" {
		t.Fatal(r, err)
	}
	d.Config.Datasets = json.RawMessage(`{"retrieval_model":"multiple","reranking_model":{"reranking_provider_name":"acme","reranking_model_name":"rerank"},"score_threshold":0.8}`)
	r, err = d.Search("chat")
	if err != nil || !r.Rerank || r.Reranker.Model != "rerank" || r.ScoreThreshold != 0 || r.TopK != 4 {
		t.Fatal(r, err)
	}
}
