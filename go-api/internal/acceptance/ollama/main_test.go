package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalModelProtocol(t *testing.T) {
	post := func(path, body, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(path, w.Code)
		}
		return w
	}
	post("/api/chat", "{}", "incorrect", 401)
	post("/api/chat", "{}", testKey, 400)
	w := post("/api/chat", `{"model":"dify-local-chat","messages":[{"role":"user","content":"ping"}],"stream":true}`, testKey, 200)
	dec := json.NewDecoder(w.Body)
	var text string
	for i := 0; i < 3; i++ {
		var row struct {
			Done    bool
			Message struct{ Content string }
			Count   int `json:"eval_count"`
		}
		if dec.Decode(&row) != nil || row.Done != (i == 2) || row.Done && row.Count != 2 {
			t.Fatal(row)
		}
		text += row.Message.Content
	}
	if text != "hello world" || !w.Flushed {
		t.Fatal(text)
	}
	w = post("/api/embed", `{"model":"dify-local-embed","input":["Pear","pear","orange"]}`, testKey, 200)
	var result struct{ Embeddings [][64]float64 }
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Embeddings) != 3 || result.Embeddings[0] != result.Embeddings[1] || result.Embeddings[0] == result.Embeddings[2] {
		t.Fatal("embeddings")
	}
}
