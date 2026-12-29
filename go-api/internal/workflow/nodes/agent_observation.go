package nodes

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type AgentObservation struct {
	Messages []provider.ToolMessage
	Text     string
	Files    []engine.File
	Usage    engine.Usage
}

// ToolEngine normalizes JSON in the textual parts before adding structured
// results. It preserves repeats in the JSON-only channel and suppresses
// variables and JSON messages explicitly marked as internal.
func normalizedJSON(text string) string {
	if !json.Valid([]byte(text)) {
		return text
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return text
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return text
	}
	return string(raw)
}

func (rt ToolRuntime) InvokeFunction(ctx context.Context, fn AgentFunction, params any) (AgentObservation, error) {
	return rt.invokeAgent(ctx, fn, params, false)
}

func (rt ToolRuntime) InvokeNative(ctx context.Context, tool NativeTool, params engine.Fields) (AgentObservation, error) {
	return rt.invokeAgent(ctx, tool.Function(rt), params, true)
}

func (rt ToolRuntime) invokeAgent(ctx context.Context, fn AgentFunction, params any, native bool) (AgentObservation, error) {
	var obs AgentObservation
	if native {
		obs.Messages = []provider.ToolMessage{}
	}
	if fn.Invoke == nil {
		return obs, provider.ErrInvalid
	}
	stream := newToolStream(ctx, "", rt, nil)
	var parts, structured []string
	usage, err := fn.Invoke(ctx, params, func(m provider.ToolMessage) error {
		before := len(stream.files)
		if err := stream.accept(m); err != nil {
			return err
		}
		if len(stream.files) > before {
			f := stream.files[before]
			if native {
				text, mapped, err := nativeMediaObservation(f)
				if err != nil {
					return err
				}
				obs.Messages = append(obs.Messages, mapped)
				parts = append(parts, text)
				return nil
			}
			ext := f.Extension
			if ext == "" {
				ext = ".bin"
			}
			text := "text='/files/tools/" + f.RelatedID() + ext + "'"
			if f.Type == "image" {
				text = "image has been created and sent to user already, you do not need to create it, just tell the user to check it now."
			}
			parts = append(parts, text)
			return nil
		}
		if native {
			obs.Messages = append(obs.Messages, m)
		}
		switch m.Type {
		case "text":
			parts = append(parts, m.Message["text"].(string))
		case "link":
			parts = append(parts, "result link: "+m.Message["text"].(string)+". please tell user to check it.")
		case "json":
			if m.Message["suppress_output"] == true {
				return nil
			}
			data, err := json.Marshal(m.Message["json_object"])
			if err != nil {
				return provider.ErrProtocol
			}
			structured = append(structured, pyjson.Format(data, false))
		}
		return nil
	})
	obs.Usage = usage
	if err != nil {
		return obs, err
	}
	if err = ctx.Err(); err != nil {
		return obs, err
	}
	if len(structured) > 0 {
		existing := map[string]bool{}
		for _, text := range parts {
			existing[normalizedJSON(text)] = true
		}
		for _, text := range structured {
			if !existing[normalizedJSON(text)] {
				parts = append(parts, text)
			}
		}
	}
	obs.Text, obs.Files = strings.Join(parts, ""), stream.files
	return obs, nil
}

func nativeMediaObservation(f engine.File) (string, provider.ToolMessage, error) {
	summary := struct {
		Method    string `json:"transfer_method"`
		Reference string `json:"reference,omitempty"`
		URL       string `json:"url,omitempty"`
		Filename  string `json:"filename,omitempty"`
		MIME      string `json:"mime_type,omitempty"`
		Size      *int64 `json:"size,omitempty"`
	}{Method: f.TransferMethod, Filename: f.Filename, MIME: f.MIMEType}
	if f.Size >= 0 {
		summary.Size = &f.Size
	}
	kind := "file"
	m := provider.ToolMessage{Type: "file", Message: engine.Fields{}, Meta: engine.Fields{"file": f}}
	if f.TransferMethod == "remote_url" {
		kind, summary.URL = "link", f.RemoteURL
	} else {
		id := f.RelatedID()
		if id == "" {
			return "", m, provider.ErrProtocol
		}
		summary.Reference = engine.FileReference(id)
		if f.TransferMethod == "tool_file" {
			ext := f.Extension
			if ext == "" {
				ext = ".bin"
			}
			m.Type = "binary_link"
			if f.Type == "image" {
				m.Type = "image_link"
			}
			m.Message = engine.Fields{"text": "/files/tools/" + id + ext}
			m.Meta = engine.Fields{"tool_file_id": id, "mime_type": f.MIMEType, "filename": f.Filename}
		}
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return "", m, err
	}
	return "\nTool generated media " + kind + ": " + string(raw) + " (call `read_media` with `file` set to this object only if you need to inspect its content).\n", m, nil
}
