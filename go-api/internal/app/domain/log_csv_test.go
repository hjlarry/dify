package domain

import (
	"strings"
	"testing"
	"time"
)

func TestExportCSV(t *testing.T) {
	r := LogRow{Created: time.Date(2026, 12, 31, 4, 5, 6, 120000000, time.FixedZone("East", 8*3600)), User: "=cmd", AccountName: "@name", Run: "r", Input: `{"sys.query":"private","z":"\u4f60","nested":{"sys.q":"yes"}}`, Response: "\"answer\"\r\n", Status: "failed", Source: "web"}
	csv, err := ExportCSV("workflow", "app", "workflow")
	if err != nil {
		t.Fatal(err)
	}
	header := `"app_id","app_type","end_user_id","account_id","account_name","run_id","created_at","user_input","app_response","status","trigger_by"`
	want := `"app","Workflow","'=cmd","","'@name","r","2026-12-30T20:05:06.120000+00:00","{""z"": ""你"", ""nested"": {""sys.q"": ""yes""}}","""answer""` + "\r\n" + `","failed","web"`
	if csv.Header() != "\ufeff"+header+"\r\n" || csv.Line(r) != want+"\r\n" {
		t.Fatalf("header %q, row %q", csv.Header(), csv.Line(r))
	}
	if line := csvLine([]string{"=x", "+x", "-x", "@x", "\tx", "\rx", "\nx", " x"}); line != `"'=x","'+x","'-x","'@x",`+"\"'\tx\",\"'\rx\",\"\nx\",\" x\"\r\n" {
		t.Fatalf("formula %q", line)
	}
	r.Created = r.Created.Truncate(time.Second)
	r.Variables = `{"b":2,"a":1}`
	r.Input = "query"
	for mode, name := range map[string]string{"chat": "Chatbot", "agent-chat": "Agent", "advanced-chat": "Chatflow", "agent": "New Agent"} {
		kind := "conversation"
		if mode == "agent" {
			kind = "agent"
		}
		c, err := ExportCSV(kind, "app", mode)
		line := c.Line(r)
		if err != nil || !strings.Contains(line, name) || !strings.Contains(line, "20:05:06+00:00") {
			t.Fatal(err, line)
		}
		if mode == "agent" {
			if !strings.Contains(line, `"query"`) || !strings.HasSuffix(line, `"failed","web","app"`+"\r\n") {
				t.Fatal(line)
			}
		} else if !strings.Contains(line, `"{""b"": 2, ""a"": 1}"`) || strings.Contains(line, "failed") != (mode == "advanced-chat") {
			t.Fatal(line)
		}
	}
	if v := workflowCell(`{"key":1,"nested":{"sys.q":2}}`, true); v != `{"key":1,"nested":{"sys.q":2}}` {
		t.Fatal("changed unfiltered text", v)
	}
	if _, err = ExportCSV("conversation", "app", "unsupported"); err == nil {
		t.Fatal("unsupported conversation mode")
	}
}
