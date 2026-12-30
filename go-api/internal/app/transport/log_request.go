package transport

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type exportInput struct {
	filters    domain.ExportFilters
	start, end string
	labels     []domain.ExportLabel
	estimate   *int64
}

// Pydantic accepts UTC or offset-aware datetimes, dates and Unix seconds
// (milliseconds above the 2e10 threshold). The SQL columns are microseconds.
func exportBound(raw any) (*time.Time, bool) {
	if raw == nil {
		return nil, true
	}
	var value string
	switch v := raw.(type) {
	case json.Number:
		value = v.String()
	case string:
		value = strings.TrimSpace(v)
	default:
		return nil, false
	}
	var t time.Time
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		if math.Abs(seconds) > 2e10 {
			seconds /= 1000
		}
		if math.IsNaN(seconds) || seconds >= 253402300800 || seconds < -62135596800 {
			return nil, false
		}
		whole, frac := math.Modf(seconds)
		t = time.Unix(int64(whole), int64(math.Round(frac*1e6))*1000)
	} else {
		value = strings.ToUpper(strings.Replace(value, " ", "T", 1))
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", "2006-01-02T15:04Z07:00", "2006-01-02T15:04Z0700", "2006-01-02T15:04", time.DateOnly} {
			if t, err = time.Parse(layout, value); err == nil {
				break
			}
		}
		if err != nil {
			return nil, false
		}
	}
	t = t.UTC().Truncate(time.Microsecond)
	return &t, t.Year() >= 1 && t.Year() <= 9999
}

func exportLabels(values []any) ([]domain.ExportLabel, bool) {
	if len(values) > 200 {
		return nil, false
	}
	labels := make([]domain.ExportLabel, 0, len(values))
	for _, item := range values {
		v, ok := item.(map[string]any)
		if !ok || len(v) != 3 {
			return nil, false
		}
		raw, _ := v["id"].(string)
		id, err := uuid.Parse(raw)
		label, ok := v["label"].(string)
		source, _ := v["source"].(string)
		if err != nil || !ok || utf8.RuneCountInString(label) > 255 || source != "account" && source != "end-user" {
			return nil, false
		}
		labels = append(labels, domain.ExportLabel{ID: id.String(), Source: source, Label: label})
	}
	return labels, true
}

func exportSource(value string) (string, bool) {
	key, tail, colon := strings.Cut(value, ":")
	key = strings.ToLower(key)
	if !colon || key != "webapp" && key != "workflow" {
		return value, true
	}
	parts := strings.Split(tail, ":")
	if len(parts) != 1 && (key == "webapp" || len(parts) < 4) {
		return "", false
	}
	for i, p := range parts {
		if p == "" {
			return "", false
		}
		if i < 2 {
			id, err := uuid.Parse(p)
			if err != nil {
				return "", false
			}
			parts[i] = id.String()
		}
	}
	return key + ":" + strings.Join(parts, ":"), true
}

func (in *exportInput) parse(kind string, data map[string]any) error {
	var invalid error = identity.Reject(422, "unprocessable_entity", "Invalid log export filters.")
	if kind == "agent" {
		invalid = domain.Invalid("Invalid log export filters.")
	}
	if data == nil {
		return invalid
	}
	for field := range data {
		switch field {
		case "end_user_ids", "account_ids", "estimated_rows", "identity_labels":
		case "keyword":
			if kind == "agent" {
				return invalid
			}
		case "start", "end":
			if kind == "workflow" {
				return invalid
			}
		case "status", "created_at__before", "created_at__after":
			if kind != "workflow" {
				return invalid
			}
		case "annotation_status", "sort_by":
			if kind != "conversation" {
				return invalid
			}
		case "sources":
			if kind != "agent" {
				return invalid
			}
		default:
			return invalid
		}
	}
	if v := data["estimated_rows"]; v != nil {
		n, ok := v.(json.Number)
		if !ok {
			return invalid
		}
		estimate, err := n.Int64()
		if err != nil || estimate < 0 {
			return invalid
		}
		in.estimate = &estimate
	}
	if v, present := data["identity_labels"]; present {
		items, ok := v.([]any)
		if !ok {
			return invalid
		}
		if in.labels, ok = exportLabels(items); !ok {
			return invalid
		}
	}
	f := &in.filters
	for key, out := range map[string]*[]string{"end_user_ids": &f.Users, "account_ids": &f.Accounts, "sources": &f.Sources} {
		v, present := data[key]
		if !present {
			continue
		}
		items, ok := v.([]any)
		if !ok || len(items) > 100 {
			return invalid
		}
		for _, item := range items {
			raw, ok := item.(string)
			if !ok {
				return invalid
			}
			if key == "sources" {
				raw = strings.TrimSpace(raw)
				if raw == "" {
					continue
				}
				source, ok := exportSource(raw)
				if !ok {
					return invalid
				}
				*out = append(*out, source)
			} else {
				id, err := uuid.Parse(raw)
				if err != nil {
					return invalid
				}
				*out = append(*out, id.String())
			}
		}
	}
	if kind != "agent" && data["keyword"] != nil {
		keyword, ok := data["keyword"].(string)
		if !ok {
			return invalid
		}
		f.Keyword = &keyword
	}
	if kind == "workflow" {
		if v := data["status"]; v != nil {
			status, _ := v.(string)
			switch status {
			case "scheduled", "running", "succeeded", "failed", "stopped", "partial-succeeded", "paused":
				f.Status = &status
			default:
				return invalid
			}
		}
		var ok bool
		if f.Start, ok = exportBound(data["created_at__after"]); !ok {
			return invalid
		}
		if f.End, ok = exportBound(data["created_at__before"]); !ok {
			return invalid
		}
		if f.Start != nil && f.End != nil && f.Start.After(*f.End) {
			return domain.Invalid("The start time must be before or equal to the end time.")
		}
		return nil
	}
	for key, out := range map[string]*string{"start": &in.start, "end": &in.end} {
		if v := data[key]; v != nil {
			text, ok := v.(string)
			if !ok {
				return invalid
			}
			*out = text
		}
	}
	if kind == "conversation" {
		f.Sort, f.Annotation = "-updated_at", "all"
		if v, present := data["sort_by"]; present {
			f.Sort, _ = v.(string)
			switch f.Sort {
			case "created_at", "-created_at", "updated_at", "-updated_at":
			default:
				return invalid
			}
		}
		if v, present := data["annotation_status"]; present {
			f.Annotation, _ = v.(string)
			switch f.Annotation {
			case "annotated", "not_annotated", "all":
			default:
				return invalid
			}
		}
	}
	return nil
}

func (a API) createExport(w http.ResponseWriter, r *http.Request, sc domain.Scope, kind, target, _ string) error {
	ctx := r.Context()
	app, err := a.Service.AdmitExport(ctx, sc, kind, target)
	if err != nil {
		return err
	}
	var data map[string]any
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil || dec.Decode(new(any)) != io.EOF {
		data = nil
	}
	var in exportInput
	if err = in.parse(kind, data); err != nil {
		return err
	}
	sc.App = app.App
	if kind == "agent" {
		sc.Agent = target
	}
	if err = a.Service.ResolveExportFilters(ctx, sc, kind, &in.filters, in.start, in.end); err != nil {
		return err
	}
	if kind == "agent" {
		if _, err = a.Service.AgentExportSelection(ctx, sc, in.filters, true); err != nil {
			return err
		}
	}
	task := domain.NewExportTask(sc, kind, target, in.filters, in.labels, in.estimate, time.Now())
	if err = a.Service.Apps.SaveExport(ctx, task, ""); err != nil {
		return err
	}
	httpserver.WriteJSON(w, http.StatusAccepted, domain.View{"task_id": task.ID, "status": task.Status, "estimated_rows": task.Estimated})
	return nil
}

func (a API) previewExport(w http.ResponseWriter, r *http.Request, sc domain.Scope, kind, target, _ string) error {
	ctx := r.Context()
	app, err := a.Service.AdmitExport(ctx, sc, kind, target)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	if kind == "agent" {
		sc.Agent = target
		values := r.URL.Query()
		q = make(url.Values)
		for _, key := range []string{"start", "end"} {
			if values.Has(key) {
				q.Set(key, values.Get(key))
			}
		}
		for _, key := range []string{"end_user_ids", "account_ids", "sources"} {
			q[key] = logValues(values, key)
		}
	}
	data := map[string]any{}
	for key, values := range q {
		switch key {
		case "identity_labels", "estimated_rows":
			return identity.Reject(422, "unprocessable_entity", "Invalid log export filters.")
		case "end_user_ids", "account_ids", "sources":
			items := make([]any, len(values))
			for i, v := range values {
				items[i] = v
			}
			data[key] = items
		default:
			data[key] = q.Get(key)
		}
	}
	var in exportInput
	if err = in.parse(kind, data); err != nil {
		return err
	}
	sc.App = app.App
	if err = a.Service.ResolveExportFilters(ctx, sc, kind, &in.filters, in.start, in.end); err != nil {
		return err
	}
	var count *domain.ExportCounts
	switch kind {
	case "conversation":
		count, err = a.Service.Apps.ConversationExport(ctx, sc, app.Mode, in.filters, nil)
	case "agent":
		var selection domain.LogSelection
		selection, err = a.Service.AgentExportSelection(ctx, sc, in.filters, false)
		if err == nil {
			count, err = a.Service.Apps.AgentPreview(ctx, sc, selection)
		}
	case "workflow":
		count, err = a.Service.Apps.WorkflowExport(ctx, sc, in.filters, nil)
	}
	if err != nil {
		return err
	}
	if kind == "workflow" {
		var rows *int64
		if count != nil {
			rows = &count.Rows
		}
		httpserver.WriteJSON(w, http.StatusOK, domain.View{"row_count": rows})
		return nil
	}
	var counts domain.View
	if count != nil {
		if kind == "conversation" {
			counts = domain.View{"conversation_count": count.Logs, "message_count": count.Rows}
		} else {
			counts = domain.View{"log_count": count.Logs, "row_count": count.Rows}
		}
	}
	httpserver.WriteJSON(w, http.StatusOK, domain.View{"counts": counts})
	return nil
}
