package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strings"
)

type CallLogQuery struct {
	StepKey     string
	Offset      int
	Revision    *int
	Call, After string
	Historical  bool
	Sequence    int32
	Limit       int
}

type CallLogPage struct {
	Items []CallLogSummary `json:"items"`
	Next  *string          `json:"next_call_id"`
}

type CallLogEvent struct {
	Sequence int32   `json:"sequence"`
	Role     string  `json:"role"`
	Type     string  `json:"type"`
	Payload  any     `json:"payload"`
	Created  *string `json:"created_at"`
}

type CallFileInfo struct {
	Reference string `json:"reference"`
	Name      string `json:"name"`
	MIME      string `json:"mime_type"`
	Size      int32  `json:"size"`
	Variable  string `json:"variable_name,omitempty"`
	Kind      string `json:"variable_type,omitempty"`
}

type CallLogFile struct {
	CallFileInfo
	ID           string `json:"-"`
	Key          string `json:"-"`
	Availability string `json:"availability"`
	Source       string `json:"source_url,omitempty"`
	Download     string `json:"download_url,omitempty"`
}

type CallExchange struct {
	CallLogSummary
	StatusMessage string          `json:"status_message,omitempty"`
	TargetName    string          `json:"target_name,omitempty"`
	TargetIcon    *CallTargetIcon `json:"target_icon,omitempty"`
	Gap           *CallInputGap   `json:"input_gap,omitempty"`
	Input         any             `json:"input"`
	Output        any             `json:"output"`
	Messages      []CallLogEvent  `json:"messages"`
	More          bool            `json:"has_more"`
	Next          int32           `json:"next_sequence"`
}

// Thinking conveys delivery metadata only. A download requires a separate,
// acknowledged message attachment or an authorized console read.
type ThinkingFile struct {
	CallFileInfo
	Source *string `json:"source_url"`
}

type CallThinking struct {
	CallExchange
	Files []ThinkingFile `json:"files"`
}

type CallCursor struct {
	Summary CallLogSummary
	Next    int32
}

type CallTraceStatus struct {
	State  string  `json:"state"`
	Reason *string `json:"reason"`
}

type CallLogDetail struct {
	InternalTrace    *CallTraceStatus `json:"internal_trace,omitempty"`
	PreviousOwner    *CallLinkOwner   `json:"-"`
	PreviousLocation *CallLogLocation `json:"previous_location,omitempty"`
	TraceOwner       *CallTraceLink   `json:"-"`
	Trace            *CallTraceLink   `json:"third_party_trace,omitempty"`
	CallExchange
	ErrorMessage    string           `json:"error_message,omitempty"`
	Files           []CallLogFile    `json:"files"`
	TargetExecution *NativeLogTarget `json:"target_execution,omitempty"`
	Usage           *CallUsage       `json:"usage"`
}

type CallUsage struct {
	ID         string  `json:"usage_id"`
	Source     string  `json:"source"`
	Total      int64   `json:"total_tokens"`
	Prompt     *int64  `json:"prompt_tokens"`
	Completion *int64  `json:"completion_tokens"`
	Cost       *string `json:"cost"`
	Currency   *string `json:"currency"`
}

func NewCallUsage(tenant, kind, execution string, total int64) *CallUsage {
	digest := sha256.Sum256([]byte(tenant + ":" + kind + ":" + execution))
	return &CallUsage{ID: hex.EncodeToString(digest[:]), Source: kind, Total: total}
}

type CallTargetIcon struct {
	Type       string  `json:"icon_type"`
	Icon       *string `json:"icon"`
	Background *string `json:"icon_background"`
	URL        *string `json:"icon_url"`
}

type CallInspection struct {
	Trace       map[string]any      `json:"trace,omitempty"`
	Raw         map[string]any      `json:"raw,omitempty"`
	CallerOwner *CallLinkOwner      `json:"-"`
	Caller      *CallLogLocation    `json:"caller_location,omitempty"`
	Summary     *CallUsageSummary   `json:"usage_summary,omitempty"`
	Page        *CallLogPage        `json:"page,omitempty"`
	Detail      *CallLogDetail      `json:"detail,omitempty"`
	Target      *NativeLogTarget    `json:"target_execution,omitempty"`
	Workflow    *CallWorkflowSource `json:"workflow,omitempty"`
}

type CallWorkflowSource struct {
	App string `json:"app_id"`
	Run string `json:"run_id"`
}

func CallLogURL(raw string, originOnly bool) string {
	if len(raw) > 2048 || strings.Contains(strings.ToLower(raw), callRedacted) || strings.Contains(raw, "\\") || strings.IndexFunc(raw, func(r rune) bool { return r < 33 }) >= 0 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
		return ""
	}
	if originOnly {
		return "https://" + u.Host
	}
	return raw
}

// File slots preserve variable declaration order and order values within
// each variable. A single delivered file can occupy multiple positions.
func OrderedCallFiles(files []CallLogFile, raw []byte) []CallLogFile {
	type slot struct {
		FileSlot
		ID string `json:"file_id"`
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || len(entries) == 0 {
		return files
	}
	byID := make(map[string]CallLogFile, len(files))
	for _, f := range files {
		byID[f.ID] = f
	}
	var names []string
	groups := map[string][]slot{}
	bound := map[string]bool{}
	for _, item := range entries {
		var s slot
		if json.Unmarshal(item, &s) != nil || !s.Valid() {
			continue
		}
		if _, ok := byID[s.ID]; !ok {
			continue
		}
		if len(groups[s.Name]) == 0 {
			names = append(names, s.Name)
		}
		groups[s.Name] = append(groups[s.Name], s)
		bound[s.ID] = true
	}
	ordered := make([]CallLogFile, 0, len(files))
	for _, name := range names {
		group := groups[name]
		sort.SliceStable(group, func(i, j int) bool { return group[i].Index < group[j].Index })
		for _, s := range group {
			f := byID[s.ID]
			f.Variable, f.Kind = callLogText(s.Name, 0), s.Kind
			ordered = append(ordered, f)
		}
	}
	for _, f := range files {
		if !bound[f.ID] {
			ordered = append(ordered, f)
		}
	}
	return ordered
}
