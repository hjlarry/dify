package engine

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// File is an immutable reference. The host authorizes and resolves its URL.
// Generated URLs and storage paths are never part of a workflow checkpoint.
type File struct {
	ID, Type, TransferMethod, RemoteURL, Reference string
	Filename, Extension, MIMEType                  string
	Size                                           int64
	URL                                            string
}

func (f File) validate() error {
	switch f.Type {
	case "document", "image", "audio", "video", "custom":
	default:
		return fmt.Errorf("%w: invalid file type", ErrType)
	}
	switch f.TransferMethod {
	case "remote_url":
		if !strings.HasPrefix(f.RemoteURL, "http://") && !strings.HasPrefix(f.RemoteURL, "https://") {
			return fmt.Errorf("%w: invalid remote file URL", ErrType)
		}
	case "local_file", "tool_file", "datasource_file":
		if f.Reference == "" {
			return fmt.Errorf("%w: missing file reference", ErrType)
		}
	default:
		return fmt.Errorf("%w: invalid file transfer method", ErrType)
	}
	return nil
}

func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (f File) MarshalJSON() ([]byte, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"dify_model_identity": "__dify__file__", "id": optional(f.ID), "type": f.Type, "transfer_method": f.TransferMethod,
		"remote_url": optional(f.RemoteURL), "reference": optional(f.Reference), "filename": optional(f.Filename),
		"extension": optional(f.Extension), "mime_type": optional(f.MIMEType), "size": f.Size,
	})
}

func (f *File) UnmarshalJSON(data []byte) error {
	var in struct {
		Identity  string `json:"dify_model_identity"`
		ID        string `json:"id"`
		Type      string `json:"type"`
		Transfer  string `json:"transfer_method"`
		Remote    string `json:"remote_url"`
		Reference string `json:"reference"`
		Related   string `json:"related_id"`
		Filename  string `json:"filename"`
		Extension string `json:"extension"`
		MIME      string `json:"mime_type"`
		Size      *int64 `json:"size"`
	}
	if err := json.Unmarshal(data, &in); err != nil || in.Identity != "" && in.Identity != "__dify__file__" {
		return fmt.Errorf("%w: invalid file", ErrType)
	}
	if in.Reference == "" {
		in.Reference = in.Related
	}
	file := File{ID: in.ID, Type: in.Type, TransferMethod: in.Transfer, RemoteURL: in.Remote, Reference: in.Reference, Filename: in.Filename, Extension: in.Extension, MIMEType: in.MIME, Size: -1}
	if in.Size != nil {
		file.Size = *in.Size
	}
	if err := file.validate(); err != nil {
		return err
	}
	*f = file
	return nil
}

func (f File) RelatedID() string {
	encoded, ok := strings.CutPrefix(f.Reference, "dify-file-ref:")
	if !ok {
		return f.Reference
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
	var payload struct {
		ID string `json:"record_id"`
	}
	if err != nil || json.Unmarshal(raw, &payload) != nil || payload.ID == "" {
		return f.Reference
	}
	return payload.ID
}

func (f File) Link() string {
	if f.URL != "" {
		return f.URL
	}
	if f.TransferMethod == "remote_url" {
		return f.RemoteURL
	}
	return ""
}

func (f File) Markdown() string {
	url := f.Link()
	if f.Type == "image" {
		return "![" + f.Filename + "](" + url + ")"
	}
	name := f.Filename
	if name == "" {
		name = url
	}
	return "[" + name + "](" + url + ")"
}

func (f File) Attribute(name string) (any, bool) {
	switch name {
	case "name":
		return optional(f.Filename), true
	case "type":
		return f.Type, true
	case "size":
		return f.Size, true
	case "transfer_method":
		return f.TransferMethod, true
	case "extension":
		return optional(f.Extension), true
	case "mime_type":
		return optional(f.MIMEType), true
	case "url":
		return optional(f.Link()), true
	case "related_id":
		return optional(f.RelatedID()), true
	}
	return nil, false
}

// FileReference is the canonical transport representation of a resolved file ID.
func FileReference(id string) string {
	raw, _ := json.Marshal(struct {
		ID string `json:"record_id"`
	}{id})
	return "dify-file-ref:" + base64.URLEncoding.EncodeToString(raw)
}
