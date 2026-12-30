package domain

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Stop flags in a malformed envelope are ignored together.
func AgentMessageOutcome(status string, failure *string, metadata string) (string, *string) {
	var fields map[string]any
	if json.Unmarshal([]byte(metadata), &fields) != nil {
		fields = nil
	}
	for _, key := range []string{"agent_stop_confirmed", "agent_stop_requested"} {
		if flag, present := fields[key]; present {
			if _, ok := flag.(bool); !ok {
				fields = nil
				break
			}
		}
	}
	original := ""
	if failure != nil {
		original = *failure
	}
	switch {
	case original == "native_run_failed":
		reason := "The Agent execution failed."
		return "failed", &reason
	case original == "native_run_stopped" || fields["agent_stop_confirmed"] == true:
		reason := "The Agent execution was stopped."
		return "stopped", &reason
	}
	if original == "" && fields["agent_stop_requested"] == true {
		reason := "A stop was requested for this Agent run."
		failure = &reason
	}
	switch {
	case original != "" || status == "error":
		return "failed", failure
	case status == "paused":
		return "paused", failure
	default:
		return "success", failure
	}
}

func logPayload(raw string) map[string]any {
	var value map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&value) != nil || !json.Valid([]byte(raw)) {
		return nil
	}
	return value
}

func workflowQuestion(inputs map[string]any, title string) string {
	composition := obj(obj(inputs["agent_backend_request"])["composition"])
	layers := entries(composition["layers"])
	var prompts []string
	for _, source := range [][2]string{{"workflow_node_job_prompt", "user"}, {"workflow_user_prompt", "user"}, {"user_prompt", "text"}} {
		for _, layer := range layers {
			if obj(layer)["name"] != source[0] {
				continue
			}
			prompt := strings.TrimSpace(text(obj(obj(layer)["config"])[source[1]]))
			if prompt != "" {
				prompts = append(prompts, prompt)
			}
		}
	}
	if len(prompts) == 0 {
		return title
	}
	return strings.Join(prompts, "\n\n")
}

func workflowAnswer(raw string) string {
	fields := logPayload(raw)
	for _, k := range []string{"output", "text", "answer"} {
		if v, ok := fields[k].(string); ok {
			return v
		}
	}
	if len(fields) > 0 {
		result, _ := pyjson.Ordered(raw, "")
		return result
	}
	return ""
}

func logAmount(values ...any) string {
	for _, value := range values {
		switch n := value.(type) {
		case string:
			if n != "" {
				return n
			}
		case json.Number:
			if f, err := n.Float64(); err == nil && f != 0 {
				return n.String()
			}
		}
	}
	return "0"
}

func logUsage(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if x, err := n.Float64(); err == nil && x < math.MaxInt64 && x >= math.MinInt64 {
			return int64(x)
		}
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return i
		}
	}
	return 0
}

func WorkflowLogMessage(title, inputs, outputs, metadata string, elapsed float64) View {
	meta := logPayload(metadata)
	usage := obj(obj(obj(meta["agent_log"])["agent_backend"])["usage"])
	prompt, completion := logUsage(usage["prompt_tokens"]), logUsage(usage["completion_tokens"])
	total := logUsage(logAmount(usage["total_tokens"], meta["total_tokens"]))
	if total == 0 {
		total = prompt + completion
	}
	if latency, err := strconv.ParseFloat(logAmount(usage["latency"]), 64); err == nil && latency > 0 && !math.IsInf(latency, 0) {
		elapsed = latency
	}
	currency := text(usage["currency"])
	if currency == "" {
		currency = text(meta["currency"])
	}
	question, answer := AgentNodeExchange(title, inputs, outputs)
	return View{"query": question, "answer": answer, "feedback_enabled": false,
		"feedbacks": []View{}, "agent_thoughts": []View{}, "message_tokens": prompt, "answer_tokens": completion, "total_tokens": total,
		"total_price": logAmount(usage["total_price"], meta["total_price"]), "currency": currency, "latency": elapsed}
}

func AgentNodeExchange(title, inputs, outputs string) (string, string) {
	return workflowQuestion(logPayload(inputs), title), workflowAnswer(outputs)
}
