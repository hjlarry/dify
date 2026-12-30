package domain

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrMessageFile       = identity.Reject(404, "file_not_found", "The requested file was not found.")
	ErrMessageFileDenied = identity.Reject(403, "file_access_denied", "Access to the requested file is denied.")
	ErrToolSignature     = identity.Reject(403, "forbidden", "Invalid request.")
	ErrFile              = identity.Reject(404, "not_found", "File not found")
	ErrPreview           = identity.Reject(404, "not_found", "File not found or signature is invalid")
	ErrType              = identity.Reject(415, "unsupported_file_type", "File type not allowed.")
	ErrNoFile            = identity.Reject(400, "no_file_uploaded", "Please upload your file.")
	ErrFileName          = identity.Reject(400, "filename_not_exists_error", "The specified filename does not exist.")
	ErrTooMany           = identity.Reject(400, "too_many_files", "Only one file is allowed.")
	ErrTooLarge          = identity.Reject(413, "file_too_large", "File size exceeded.")
	ErrBlocked           = identity.Reject(400, "file_extension_blocked", "The file extension is blocked for security reasons.")
)

type Upload struct {
	ID, Tenant, Actor, Role        string
	Key, Storage, Digest           string
	Conversation, AgentRun         string
	Name, Extension, Media, Source string
	Size                           int64
	Created                        time.Time
	Used                           bool
}

func (f Upload) Response() Object {
	return Object{"id": f.ID, "name": f.Name, "size": f.Size, "extension": f.Extension, "mime_type": f.Media, "created_by": f.Actor, "created_at": f.Created.Unix(),
		"tenant_id": f.Tenant, "reference": nil, "preview_url": nil, "source_url": f.Source, "original_url": nil, "user_id": nil, "conversation_id": nil, "file_key": nil}
}
func (f Upload) Readable() bool {
	return f.ID != "" && f.Size >= 0 && UploadKey(f.Tenant, f.Key)
}

func UploadKey(tenant, key string) bool {
	return tenant != "" && strings.HasPrefix(key, "upload_files/"+tenant+"/") && path.Clean(key) == key
}

type FileInput struct {
	Name, Media, Source string
	Data                []byte
	Text                bool
}

type UploadLimits struct {
	File            int      `json:"file_size_limit"`
	Knowledge       int      `json:"knowledge_file_size_limit"`
	PaidKnowledge   int      `json:"-"`
	BatchCount      int      `json:"batch_count_limit"`
	Batch           int      `json:"file_upload_limit"`
	Image           int      `json:"image_file_size_limit"`
	Video           int      `json:"video_file_size_limit"`
	Audio           int      `json:"audio_file_size_limit"`
	Skill           int      `json:"skill_file_size_limit"`
	Workflow        int      `json:"workflow_file_upload_limit"`
	ImageBatch      int      `json:"image_file_batch_limit"`
	Attachments     int      `json:"single_chunk_attachment_limit"`
	AttachmentImage int      `json:"attachment_image_file_size_limit"`
	Documents       []string `json:"-"`
	Blocked         []string `json:"-"`
}

func (l UploadLimits) Document(ext string) bool {
	return slices.Contains(l.Documents, strings.ToLower(ext))
}
func FileKind(ext string) string {
	switch strings.ToLower(ext) {
	case "jpg", "jpeg", "png", "gif", "webp", "svg":
		return "image"
	case "mp4", "mov", "mpeg", "webm":
		return "video"
	case "mp3", "m4a", "wav", "amr", "mpga":
		return "audio"
	}
	return "document"
}
func (l UploadLimits) Prepare(in FileInput, knowledge bool) (Upload, error) {
	var f Upload
	if in.Name == "" {
		return f, ErrFileName
	}
	if !utf8.ValidString(in.Name) || strings.ContainsAny(in.Name, "\x00\n\r") {
		return f, Invalid("Filename contains invalid characters")
	}
	f.Name, f.Media, f.Size, f.Source = in.Name, in.Media, int64(len(in.Data)), in.Source
	if in.Text {
		if name := []rune(f.Name); len(name) > 200 {
			f.Name = string(name[:200])
		}
		f.Extension, f.Media, f.Used = "txt", "text/plain", true
		return f, nil
	}
	if strings.ContainsAny(in.Name, "/\\") {
		return f, Invalid("Filename contains invalid characters")
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(in.Name), "."))
	if len(ext) > 40 || strings.ContainsAny(ext, "\t ") {
		return f, ErrType
	}
	f.Extension = ext
	if utf8.RuneCountInString(f.Name) > 200 {
		stem, _, _ := strings.Cut(f.Name, ".")
		name := []rune(stem)
		f.Name = string(name[:min(200, len(name))]) + "." + ext
	}
	if slices.Contains(l.Blocked, ext) {
		return f, ErrBlocked
	}
	limit := l.SizeLimit(FileKind(ext))
	if knowledge {
		if !l.Document(ext) {
			return f, ErrType
		}
		limit = l.Knowledge
	}
	if f.Size > int64(limit)<<20 {
		return f, identity.Reject(413, "file_too_large", fmt.Sprintf("File size exceeded. The limit is %d MiB.", limit))
	}
	return f, nil
}

// SizeLimit returns the configured per-file limit in MiB.
func (l UploadLimits) SizeLimit(kind string) int {
	switch kind {
	case "image":
		return l.Image
	case "audio":
		return l.Audio
	case "video":
		return l.Video
	default:
		return l.File
	}
}

// FormUpload binds a temporary grant to the original run owner. The public
// token is never part of a file response or upload record.
type FormUpload struct {
	ID, Form, Recipient, Tenant, App, User, Role string
}

var ErrFormUpload = identity.Reject(403, "invalid_upload_token", "Upload token is invalid or expired.")
