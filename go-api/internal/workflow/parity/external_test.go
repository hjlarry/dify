package parity

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// record.py replaces these executors at _run, including the Agent and
// KnowledgeFS hosts. Match only that offline boundary. Live adapters have
// their own protocol and integration suites. Never read expected events here.
func (s *sandbox) external(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	if err := ctx.Err(); err != nil {
		return engine.Result{}, err
	}
	var outputs engine.Fields
	dec := json.NewDecoder(strings.NewReader(string(s.responses[in.Node.ID])))
	dec.UseNumber()
	if err := dec.Decode(&outputs); err != nil {
		return engine.Result{}, err
	}
	call := record{"node": in.Node.ID, "outputs": outputs}
	out := engine.Result{Inputs: engine.Fields{"mock": "inputs"}, Outputs: outputs}
	switch {
	case in.Node.Type == "http-request":
		out.Inputs = engine.Fields{"url": "http://mock.url", "method": "GET"}
		out.Order = []string{"status_code", "body", "headers", "files"}
	case in.Node.Type == "tool" || in.Node.Type == "agent" && in.Node.Version == "1":
		out.Order = []string{"text", "files", "json"}
	case in.Node.Type == "knowledge-retrieval":
		out.Inputs = engine.Fields{"query": "mock query"}
		// cases.py creates source fields in this order before the corpus writer
		// sorts the JSON object keys on disk.
		var sources []string
		for _, row := range outputs["result"].([]any) {
			text, err := engine.ObjectText(row.(engine.Fields), []string{"title", "content", "metadata"})
			if err != nil {
				return out, err
			}
			sources = append(sources, text)
		}
		result, err := engine.DecodeValue(engine.ArrayObject, []byte("["+strings.Join(sources, ",")+"]"))
		if err != nil {
			return out, err
		}
		out.Outputs = engine.Fields{"result": result}
	case in.Node.Type == "knowledge-retrieval-v2" || in.Node.Type == "agent" && in.Node.Version == "2":
		out.Inputs = engine.Fields{"query": in.Variables.ByPrefix("sys")["query"]}
		call["inputs"] = out.Inputs
	default:
		return out, fmt.Errorf("unrecognized fixture executor %q", in.Node.Type)
	}
	s.mu.Lock()
	s.calls = append(s.calls, call)
	s.mu.Unlock()
	return out, nil
}
