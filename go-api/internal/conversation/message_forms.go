package conversation

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func messageForms(rows []sqlc.MessagePageFormsRow) []object {
	contents := make([]object, 0, len(rows))
	for _, row := range rows {
		var def run.FormDefinition
		if json.Unmarshal([]byte(row.FormDefinition), &def) != nil {
			continue
		}
		title := cmp.Or(def.Title, row.NodeID)
		if def.Defaults == nil {
			def.Defaults = map[string]any{}
		}
		if def.Inputs == nil {
			def.Inputs = []run.FormInput{}
		}
		if def.Actions == nil {
			def.Actions = []run.FormAction{}
		}
		definition := object{"form_id": row.FormID, "form_version": "1", "node_id": row.NodeID, "node_title": title,
			"form_content": row.RenderedContent, "inputs": def.Inputs, "actions": def.Actions, "display_in_ui": def.Display,
			"expiration_time": row.ExpirationTime.Time.Unix(), "resolved_default_values": def.Defaults}
		item := object{"type": "human_input", "workflow_run_id": row.RunID, "submitted": row.Submitted, "form_definition": definition}
		if row.Submitted {
			var data object
			if row.Action == "" || json.Unmarshal([]byte(row.SubmittedData), &data) != nil {
				continue
			}
			text := row.Action
			for _, action := range def.Actions {
				if action.ID == row.Action {
					text = action.Title
					break
				}
			}
			rendered := row.RenderedContent
			for _, field := range def.Inputs {
				replacement := ""
				if value := data[field.Name]; value != nil {
					switch field.Type {
					case "file":
						replacement = "[file]"
					case "file-list":
						values, _ := value.([]any)
						replacement = fmt.Sprintf("[%d files]", len(values))
					default:
						replacement = fmt.Sprint(value)
					}
				}
				rendered = strings.ReplaceAll(rendered, "{{#$output."+field.Name+"#}}", replacement)
			}
			item["form_submission_data"] = object{"action_id": row.Action, "action_text": text, "submitted_data": data, "rendered_content": rendered, "node_id": row.NodeID, "node_title": title}
		} else if row.FormToken != "" {
			definition["form_token"] = row.FormToken
		}
		contents = append(contents, item)
	}
	return contents
}
