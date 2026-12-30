package domain

import (
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// LogRow is a single exported message or workflow execution. Keep JSON as
// stored text until rendering so the original input order is preserved.
type LogRow struct {
	Created                          time.Time
	User, Account, AccountName       string
	Conversation, Message, Run       string
	Input, Variables, Response       string
	Rating, Feedback, Status, Source string
}

type LogCSV struct {
	kind, target, appType string
	columns               []string
}

func ExportCSV(kind, target, mode string) (LogCSV, error) {
	c := LogCSV{kind: kind, target: target}
	identity := []string{"app_id", "app_type", "end_user_id", "account_id", "account_name"}
	message := []string{"conversation_id", "message_id", "created_at", "user_input", "app_response", "feedback_rating", "feedback_content"}
	switch kind {
	case "agent":
		c.appType = "New Agent"
		c.columns = append([]string{"app_type", "end_user_id", "account_id"}, message...)
		c.columns = append(c.columns, "status", "source", "agent_id")
	case "workflow":
		c.appType = "Workflow"
		c.columns = append(identity, "run_id", "created_at", "user_input", "app_response", "status", "trigger_by")
	case "conversation":
		c.columns = append(identity, message...)
		switch mode {
		case "chat":
			c.appType = "Chatbot"
		case "agent-chat":
			c.appType = "Agent"
		case "advanced-chat":
			c.appType = "Chatflow"
			c.columns = append(c.columns, "status")
		default:
			return LogCSV{}, ErrExportScope
		}
	default:
		return LogCSV{}, ErrExportScope
	}
	return c, nil
}

// csv.writer(quoting=QUOTE_ALL) uses CRLF and protects formula-leading
// cells even if the first character is a tab or carriage return.
func csvLine(values []string) string {
	var out strings.Builder
	for i, v := range values {
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteByte('"')
		if v != "" && strings.IndexByte("=+-@\t\r", v[0]) >= 0 {
			out.WriteByte('\'')
		}
		out.WriteString(strings.ReplaceAll(v, `"`, `""`))
		out.WriteByte('"')
	}
	out.WriteString("\r\n")
	return out.String()
}

func (c LogCSV) Header() string { return "\ufeff" + csvLine(c.columns) }

func workflowCell(raw string, input bool) string {
	if !strings.Contains(raw, `\u`) && (!input || !strings.Contains(raw, "sys.")) {
		return raw
	}
	omit := ""
	if input {
		omit = "sys."
	}
	formatted, removed := pyjson.Ordered(raw, omit)
	if !removed && !strings.Contains(raw, `\u`) {
		return raw
	}
	return formatted
}

func (c LogCSV) Line(r LogRow) string {
	t := r.Created.UTC().Truncate(time.Microsecond)
	layout := "2006-01-02T15:04:05+00:00"
	if t.Nanosecond() != 0 {
		layout = "2006-01-02T15:04:05.000000+00:00"
	}
	created := t.Format(layout)
	switch c.kind {
	case "workflow":
		return csvLine([]string{c.target, c.appType, r.User, r.Account, r.AccountName, r.Run, created, workflowCell(r.Input, true), workflowCell(r.Response, false), r.Status, r.Source})
	case "agent":
		return csvLine([]string{c.appType, r.User, r.Account, r.Conversation, r.Message, created, r.Input, r.Response, r.Rating, r.Feedback, r.Status, r.Source, c.target})
	}
	if r.Variables != "" {
		if data, _ := pyjson.Ordered(r.Variables, ""); data != "{}" && data != "null" {
			r.Input = data
		}
	}
	row := []string{c.target, c.appType, r.User, r.Account, r.AccountName, r.Conversation, r.Message, created, r.Input, r.Response, r.Rating, r.Feedback}
	if c.appType == "Chatflow" {
		row = append(row, r.Status)
	}
	return csvLine(row)
}
