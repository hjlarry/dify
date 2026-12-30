package transport

import (
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (a Share) getConfiguration(r *http.Request, g connection.Guest, _ map[string]any) (any, error) {
	q := r.URL.Query()
	var conversation string
	if len(q) != 0 {
		id, err := uuid.Parse(q.Get("conversation_id"))
		if len(q) != 1 || err != nil {
			return nil, identity.Reject(400, "invalid_param", "Invalid connection configuration query.")
		}
		conversation = id.String()
	}
	return a.Service.GuestConfiguration(r.Context(), g, conversation)
}

func parseSelection(body map[string]any) (connection.SelectionInput, bool) {
	var in connection.SelectionInput
	revision, _ := body["connection_revision"].(string)
	id, err := uuid.Parse(revision)
	choices, ok := body["connections"].(map[string]any)
	if err != nil || !ok {
		return in, false
	}
	in.Revision = id.String()
	fields := 2
	if raw, present := body["conversation_id"]; present {
		fields++
		if raw != nil {
			value, _ := raw.(string)
			cid, err := uuid.Parse(value)
			if err != nil {
				return in, false
			}
			in.Conversation = cid.String()
		}
	}
	if len(body) != fields {
		return in, false
	}
	in.Choices = connection.Choices{}
	for node, raw := range choices {
		if node == "" || utf8.RuneCountInString(node) > 255 {
			return in, false
		}
		if raw == nil {
			in.Choices[node] = ""
			continue
		}
		text, _ := raw.(string)
		key, err := uuid.Parse(text)
		if err != nil {
			return in, false
		}
		in.Choices[node] = key.String()
	}
	return in, true
}

func (a Share) saveConfiguration(r *http.Request, g connection.Guest, body map[string]any) (any, error) {
	input, ok := parseSelection(body)
	if !ok {
		return nil, identity.Reject(400, "invalid_param", "Invalid connection configuration payload.")
	}
	return a.Service.SaveGuestConfiguration(r.Context(), g, input)
}

func (a Share) preflight(r *http.Request, g connection.Guest, body map[string]any) (any, error) {
	in, ok := parseSelection(body)
	if !ok {
		return nil, identity.Reject(400, "invalid_param", "Invalid connection preflight payload.")
	}
	return a.Service.GuestPreflight(r.Context(), g, "", in)
}
