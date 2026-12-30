package transport

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func pluginStrings(raw any) ([]string, bool) {
	a, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(a))
	for i, v := range a {
		s, ok := v.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

func pluginDocuments(raw any) ([]fields, bool) {
	a, ok := raw.([]any)
	if !ok || len(a) == 0 {
		return nil, false
	}
	out := make([]fields, 0, len(a))
	for _, v := range a {
		doc, _ := v.(fields)
		_, content := doc["content"].(string)
		_, typ := doc["content_type"].(string)
		if !content || !typ {
			return nil, false
		}
		for k, v := range doc {
			switch k {
			case "content", "content_type":
			case "file_id":
				if v == nil {
					delete(doc, k)
				} else if _, ok := v.(string); !ok {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		out = append(out, doc)
	}
	return out, true
}

func (a API) pluginEmbedding(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	multi := r.URL.Path == "/inner/api/invoke/multimodal-embedding"
	typ := "document"
	if raw, ok := b["input_type"]; ok {
		typ, _ = raw.(string)
	}
	var texts []string
	var docs []fields
	var ok bool
	if multi {
		docs, ok = pluginDocuments(b["documents"])
	} else {
		texts, ok = pluginStrings(b["texts"])
	}
	if !ok || typ != "document" && typ != "query" {
		httpserver.WriteError(w, 400, "invalid_param", "invalid payload")
		return
	}
	ctx := r.Context()
	m, err := a.pluginModel(ctx, actor, b, "text-embedding")
	var result fields
	if err == nil {
		c := a.Service.Workflows.Providers.Daemon
		if multi {
			result, err = c.EmbedFiles(ctx, m, docs, typ)
		} else {
			result, err = c.Embed(ctx, m, texts, typ)
		}
	}
	if err == nil {
		result, err = embeddingReply(result, len(texts)+len(docs))
	}
	pluginResult(w, result, err, !multi)
}

func (a API) pluginRerank(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	query, ok := b["query"].(string)
	docs, valid := pluginStrings(b["docs"])
	if !ok || !valid {
		httpserver.WriteError(w, 400, "invalid_param", "invalid payload")
		return
	}
	var top *int
	var threshold *float64
	if b["top_n"] != nil {
		n, valid := pluginInt(b, "top_n", 0)
		if !valid {
			httpserver.WriteError(w, 400, "invalid_param", "invalid top_n")
			return
		}
		top = &n
	}
	if x := b["score_threshold"]; x != nil {
		text, _ := x.(string)
		if n, ok := x.(json.Number); ok {
			text = n.String()
		}
		f, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			httpserver.WriteError(w, 400, "invalid_param", "invalid score_threshold")
			return
		}
		threshold = &f
	}
	ctx := r.Context()
	m, err := a.pluginModel(ctx, actor, b, "rerank")
	var data fields
	if err == nil {
		data, err = a.Service.Workflows.Providers.Daemon.Rerank(ctx, m, query, docs, threshold, top)
	}
	if err == nil {
		rows, ok := data["docs"].([]any)
		if !ok {
			err = provider.ErrProtocol
		}
		for i, v := range rows {
			doc, _ := v.(fields)
			index, ok := pluginInt(doc, "index", -1)
			text, textOK := doc["text"].(string)
			_, number := doc["score"].(json.Number)
			if !ok || index < 0 || index >= len(docs) || !textOK || !number {
				err = provider.ErrProtocol
				break
			}
			rows[i] = fields{"index": index, "score": doc["score"], "text": text}
		}
		name, _ := data["model"].(string)
		if name == "" {
			err = provider.ErrProtocol
		}
		data = fields{"model": name, "docs": rows}
	}
	pluginResult(w, data, err, false)
}

func embeddingReply(result fields, count int) (fields, error) {
	model, _ := result["model"].(string)
	vectors, ok := result["embeddings"].([]any)
	if model == "" || !ok || len(vectors) != count {
		return nil, provider.ErrProtocol
	}
	for _, row := range vectors {
		values, ok := row.([]any)
		if !ok {
			return nil, provider.ErrProtocol
		}
		for _, v := range values {
			if _, ok := v.(json.Number); !ok {
				return nil, provider.ErrProtocol
			}
		}
	}
	usage, _ := result["usage"].(fields)
	currency, cOK := usage["currency"].(string)
	latency, lOK := usage["latency"].(json.Number)
	if !cOK || !lOK {
		return nil, provider.ErrProtocol
	}
	safe := fields{"currency": currency, "latency": latency}
	for _, k := range []string{"tokens", "total_tokens"} {
		n, ok := pluginInt(usage, k, -1)
		if !ok || n < 0 {
			return nil, provider.ErrProtocol
		}
		safe[k] = n
	}
	for _, k := range []string{"unit_price", "price_unit", "total_price"} {
		text, _ := usage[k].(string)
		if n, ok := usage[k].(json.Number); ok {
			text = n.String()
		}
		v, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, provider.ErrProtocol
		}
		safe[k] = text
	}
	return fields{"model": model, "embeddings": vectors, "usage": safe}, nil
}
