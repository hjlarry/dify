package adapter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

type NotionClient struct{ client *http.Client }

func NewNotionClient() *NotionClient {
	return &NotionClient{client: outbound.NewClient(30 * time.Second)}
}

var badNotion = domain.Invalid("Error fetching Notion data.")

type notionReader struct {
	client *http.Client
	token  string
	budget int64
	calls  int
}

func (r *notionReader) request(ctx context.Context, path, cursor string, post bool) (domain.Object, error) {
	var query domain.Object
	if post {
		query = domain.Object{}
	}
	return r.query(ctx, path, cursor, query)
}
func (r *notionReader) query(ctx context.Context, path, cursor string, query domain.Object) (domain.Object, error) {
	if query != nil && cursor != "" {
		query["start_cursor"] = cursor
	}
	method := "GET"
	var body []byte
	if query != nil {
		method = "POST"
		body, _ = json.Marshal(query)
	} else if cursor != "" {
		path += "?start_cursor=" + url.QueryEscape(cursor)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.notion.com/v1/"+path, bytes.NewReader(body))
	if err != nil {
		return nil, badNotion
	}
	req.Header.Set("Notion-Version", "2022-06-28")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.token)
	return r.fetch(req)
}
func (r *notionReader) fetch(req *http.Request) (domain.Object, error) {
	if r.calls >= 10000 || r.budget <= 0 {
		return nil, badNotion
	}
	r.calls++
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, badNotion
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return nil, badNotion
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, r.budget+1))
	r.budget -= int64(len(b))
	if err != nil || r.budget < 0 || !json.Valid(b) {
		return nil, badNotion
	}
	var data domain.Object
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&data) != nil || data == nil {
		return nil, badNotion
	}
	return data, nil
}
func (r *notionReader) pages(ctx context.Context, id string, db bool, consume func([]any) error) error {
	if uuid.Validate(id) != nil {
		return badNotion
	}
	path := "blocks/" + id + "/children"
	if db {
		path = "databases/" + id + "/query"
	}
	seen := map[string]bool{}
	for cursor := ""; !seen[cursor]; {
		seen[cursor] = true
		data, err := r.request(ctx, path, cursor, db)
		if err != nil {
			return err
		}
		rows, ok := data["results"].([]any)
		if !ok {
			return badNotion
		}
		if err = consume(rows); err != nil {
			return err
		}
		if db && data["has_more"] != true {
			return nil
		}
		next, ok := data["next_cursor"]
		if !ok {
			return badNotion
		}
		if next == nil && !db {
			return nil
		}
		cursor = domain.Text(next)
		if cursor == "" {
			return badNotion
		}
	}
	return badNotion
}

func (n *NotionClient) Extract(ctx context.Context, token, id, kind string) (string, error) {
	if token == "" {
		return "", domain.ErrSourceCredential
	}
	r := notionReader{client: n.client, token: token, budget: 64 << 20}
	switch kind {
	case "page":
		return r.blocks(ctx, id, 0)
	case "database":
		return r.database(ctx, id)
	default:
		return "", badNotion
	}
}
func (n *NotionClient) LastEdited(ctx context.Context, token, id, kind string) (string, error) {
	if token == "" || uuid.Validate(id) != nil || kind != "page" && kind != "database" {
		return "", badNotion
	}
	r := notionReader{client: n.client, token: token, budget: 4 << 20}
	data, err := r.request(ctx, kind+"s/"+id, "", false)
	if err != nil {
		return "", err
	}
	t := domain.Text(data["last_edited_time"])
	if t == "" {
		return "", badNotion
	}
	return t, nil
}

func richText(raw any, prefix string) []string {
	segments, _ := raw.([]any)
	var lines []string
	for _, v := range segments {
		item := domain.Child(v)
		text := cmp.Or(domain.Text(item["plain_text"]), domain.Text(domain.Child(item["text"])["content"]))
		if text != "" {
			lines = append(lines, prefix+text)
		}
	}
	return lines
}
func (r *notionReader) blocks(ctx context.Context, id string, depth int) (string, error) {
	if depth > 64 {
		return "", badNotion
	}
	var lines []string
	err := r.pages(ctx, id, false, func(rows []any) error {
		for _, row := range rows {
			item := domain.Child(row)
			kind := domain.Text(item["type"])
			block := domain.Child(item[kind])
			if kind == "" || block == nil {
				return badNotion
			}
			child := domain.Text(item["id"])
			if kind == "table" {
				table, err := r.table(ctx, child)
				if err != nil {
					return err
				}
				if depth == 0 {
					table += "\n\n"
				}
				lines = append(lines, table)
				continue
			}
			text := richText(block["rich_text"], strings.Repeat("\t", depth))
			if item["has_children"] == true && kind != "child_page" {
				children, err := r.blocks(ctx, child, depth+1)
				if err != nil {
					return err
				}
				text = append(text, children)
			}
			line := strings.Join(text, "\n")
			switch kind {
			case "heading_1", "heading_2", "heading_3":
				line = strings.Repeat("#", int(kind[len(kind)-1]-'0')) + " " + line
			default:
				line += "\n\n"
			}
			lines = append(lines, line)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}
func (r *notionReader) table(ctx context.Context, id string) (string, error) {
	var tables []string
	err := r.pages(ctx, id, false, func(rows []any) error {
		if len(rows) == 0 {
			return nil
		}
		var table strings.Builder
		for i, row := range rows {
			cells, ok := domain.Child(domain.Child(row)["table_row"])["cells"].([]any)
			if !ok {
				return badNotion
			}
			values := make([]string, len(cells))
			for j, cell := range cells {
				if _, ok := cell.([]any); !ok {
					return badNotion
				}
				values[j] = strings.Join(richText(cell, ""), "")
			}
			table.WriteString("| " + strings.Join(values, " | ") + " |\n")
			if i == 0 {
				for j := range values {
					values[j] = "---"
				}
				table.WriteString("| " + strings.Join(values, " | ") + " |\n")
			}
		}
		tables = append(tables, table.String())
		return nil
	})
	if err != nil {
		return "", err
	}
	return strings.Join(tables, "\n"), nil
}
func (r *notionReader) database(ctx context.Context, id string) (string, error) {
	var lines []string
	err := r.pages(ctx, id, true, func(rows []any) error {
		for _, row := range rows {
			item := domain.Child(row)
			props := domain.Child(item["properties"])
			if props == nil {
				return badNotion
			}
			var b strings.Builder
			for _, key := range slices.Sorted(maps.Keys(props)) {
				prop := domain.Child(props[key])
				kind := domain.Text(prop["type"])
				raw, ok := prop[kind]
				if !ok {
					return badNotion
				}
				var value string
				switch kind {
				case "rich_text", "title":
					value = strings.Join(richText(raw, ""), "")
				case "select", "status":
					value = domain.Text(domain.Child(raw)["name"])
				case "multi_select":
					options, _ := raw.([]any)
					var names []any
					for _, v := range options {
						names = append(names, domain.Child(v)["name"])
					}
					value = notionValue(names, false)
				default:
					value = notionValue(raw, false)
				}
				if value != "" {
					b.WriteString(key + ":" + value + "\n")
				}
			}
			if v, ok := item["url"]; ok {
				b.WriteString("Row Page URL:" + domain.Text(v) + "\n")
			}
			lines = append(lines, b.String())
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

func notionValue(raw any, nested bool) string {
	switch v := raw.(type) {
	case string:
		if nested {
			quote := "'"
			if strings.Contains(v, "'") && !strings.Contains(v, "\"") {
				quote = "\""
			}
			return quote + strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\t", "\\t", "\r", "\\r", quote, "\\"+quote).Replace(v) + quote
		}
		return v
	case bool:
		if v {
			return "True"
		}
		if nested {
			return "False"
		}
	case json.Number:
		if n, _ := v.Float64(); n != 0 || nested {
			return v.String()
		}
	case []any:
		values := make([]string, len(v))
		for i, x := range v {
			values[i] = notionValue(x, true)
		}
		if len(values) > 0 || nested {
			return "[" + strings.Join(values, ", ") + "]"
		}
	case domain.Object:
		var fields []string
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if nested {
				fields = append(fields, notionValue(key, true)+": "+notionValue(v[key], true))
			} else if x := notionValue(v[key], false); x != "" {
				fields = append(fields, key+":"+x+" ")
			}
		}
		if nested {
			return "{" + strings.Join(fields, ", ") + "}"
		}
		return strings.Join(fields, "")
	case nil:
		if nested {
			return "None"
		}
	}
	return ""
}
