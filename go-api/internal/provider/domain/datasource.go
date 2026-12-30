package domain

import "fmt"

// Datasource and tool installations share the plugin credential schema.
type Datasource ToolProvider

func (p Datasource) Schema(kind string) []any            { return ToolProvider(p).Schema(kind) }
func (p Datasource) Fields(kind string) ([]Field, error) { return ToolProvider(p).Fields(kind) }

const (
	DatasourceValidate = "validate_credentials"
	DocumentPages      = "get_online_document_pages"
	DocumentContent    = "get_online_document_page_content"
	WebsiteCrawl       = "get_website_crawl"
	DriveBrowse        = "online_drive_browse_files"
	DriveDownload      = "online_drive_download_file"
)

type DatasourceRequest struct {
	Dispatch
	Datasource string
	Operation  string
	Input      Object
}

func (p Datasource) Declares(kind, name string) bool {
	if name == "" || p.Declaration["provider_type"] != kind {
		return false
	}
	entries, _ := p.Declaration["datasources"].([]any)
	for _, entry := range entries {
		row, _ := entry.(Object)
		identity, _ := row["identity"].(Object)
		if identity["name"] == name {
			return true
		}
	}
	return false
}

// ValidationCredentials mirrors the provider's credential check. Other
// operations use the stored values verbatim, including OAuth refresh tokens.
func (p Datasource) ValidationCredentials(values Credentials) (Credentials, error) {
	schema := p.Schema("api-key")
	fields, err := providerFields(schema)
	if err != nil {
		return nil, err
	}
	out := Credentials{}
	seen := 0
	for i, f := range fields {
		field := schema[i].(Object)
		kind, _ := field["type"].(string)
		value, exists := values[f.Key]
		if exists {
			seen++
		}
		if !exists || value == nil {
			if f.Required {
				return nil, ErrValidation
			}
			if f.Default == nil {
				if exists {
					out[f.Key] = nil
				}
				continue
			}
			value = f.Default
			if kind == "secret-input" || kind == "text-input" || kind == "select" {
				value = fmt.Sprint(value)
			}
		} else if kind == "secret-input" || kind == "text-input" || kind == "select" {
			text, ok := value.(string)
			if !ok {
				return nil, ErrValidation
			}
			if kind == "select" {
				options, _ := field["options"].([]any)
				matched := false
				for _, item := range options {
					option, _ := item.(Object)
					if option["value"] == text {
						matched = true
						break
					}
				}
				if !matched {
					return nil, ErrValidation
				}
			}
		}
		out[f.Key] = value
	}
	if seen != len(values) {
		return nil, ErrValidation
	}
	return out, nil
}
