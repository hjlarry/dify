// Command ollama is a loopback-only HTTP fixture for the unmodified Dify
// Ollama plugin. It is not included in either deployment image.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
)

const testKey = "local-acceptance-key"

func main() {
	port := flag.Int("port", 11435, "loopback port")
	flag.Parse()
	server := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", *port), Handler: handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 20 * time.Second}
	log.Fatal(server.ListenAndServe())
}

type request struct {
	Model    string
	Stream   bool
	Messages []struct{ Role, Content string }
	Input    []string
}

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/chat", chat)
	mux.HandleFunc("POST /api/embed", embed)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			http.Error(w, "invalid local test key", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		mux.ServeHTTP(w, r)
	})
}

func chat(w http.ResponseWriter, r *http.Request) {
	var in request
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "dify-local-chat" || len(in.Messages) == 0 {
		http.Error(w, "invalid chat input", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if in.Stream {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	}
	enc := json.NewEncoder(w)
	send := func(text string, done bool) error {
		m := map[string]any{"model": in.Model, "done": done, "message": map[string]string{"role": "assistant", "content": text}}
		if done {
			m["done_reason"] = "stop"
			m["prompt_eval_count"] = 5
			m["eval_count"] = 2
		}
		if err := enc.Encode(m); err != nil {
			return err
		}
		return http.NewResponseController(w).Flush()
	}
	if !in.Stream {
		_ = send("hello world", true)
		return
	}
	for _, s := range []string{"hello", " world", ""} {
		if send(s, s == "") != nil {
			return
		}
	}
}

func embed(w http.ResponseWriter, r *http.Request) {
	var in request
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "dify-local-embed" || len(in.Input) == 0 {
		http.Error(w, "invalid embedding input", 400)
		return
	}
	vectors := make([][64]float64, len(in.Input))
	for i, text := range in.Input {
		for _, token := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
			h := fnv.New32a()
			_, _ = h.Write([]byte(token))
			vectors[i][h.Sum32()%64]++
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"model": in.Model, "embeddings": vectors})
}
