package domain

import (
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var ErrArchived = identity.Reject(403, "archived_document_immutable", "The archived document is not editable.")

func InvalidAction(message string) error { return identity.Reject(400, "invalid_action", message) }
func IndexingError(message string) error { return identity.Reject(400, "document_indexing", message) }

type DocumentAction struct {
	Action string
	IDs    []string
	Single bool
}
type Availability struct{ Enabled, Archived bool }

func (d Availability) Active() bool { return d.Enabled && !d.Archived }
func (d Availability) Change(action, name string, completed bool) (Availability, error) {
	switch action {
	case "enable":
		d.Enabled = true
	case "disable":
		if !completed {
			return d, InvalidAction("Document: " + name + " is not completed.")
		}
		d.Enabled = false
	case "archive":
		d.Archived = true
	case "un_archive":
		d.Archived = false
	default:
		return d, InvalidAction("Invalid action: " + action)
	}
	return d, nil
}

type TypedMetadata struct {
	Type   string `json:"doc_type"`
	Values Object `json:"doc_metadata"`
}

func (m TypedMetadata) Filter() (Object, error) {
	if m.Type == "" || m.Values == nil {
		return nil, Invalid("Both doc_type and doc_metadata must be provided.")
	}
	if m.Type == "others" {
		return m.Values, nil
	}
	schema := map[string]string{
		"book":               "title language author publisher publication_date isbn category",
		"web_page":           "title url language publish_date author/publisher topic/keywords description",
		"paper":              "title language author publish_date journal/conference_name volume/issue/page_numbers doi topic/keywords abstract",
		"social_media_post":  "platform author/username publish_date post_url topic/tags",
		"wikipedia_entry":    "title language web_page_url last_edit_date editor/contributor summary/introduction",
		"personal_document":  "title author creation_date last_modified_date document_type tags/category",
		"business_document":  "title author creation_date last_modified_date document_type department/team",
		"im_chat_log":        "chat_platform chat_participants/group_name start_date end_date summary",
		"synced_from_notion": "title language author/creator creation_date last_modified_date notion_page_link category/tags description",
		"synced_from_github": "repository_name repository_description repository_owner/organization code_filename code_file_path programming_language github_link open_source_license commit_date commit_author",
	}
	fields, ok := schema[m.Type]
	if !ok {
		return nil, Invalid("Invalid doc_type.")
	}
	out := Object{}
	for _, key := range strings.Fields(fields) {
		if v, ok := m.Values[key].(string); ok {
			out[key] = v
		}
	}
	return out, nil
}
