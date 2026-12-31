package usecase

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Transfers) requestLimit() error {
	return identity.Reject(413, "upload_too_large", fmt.Sprintf("The files of this request together are above this server's limit of %.6g MiB. Send fewer or smaller files in one request.", float64(s.limits.Bytes)/(1<<20)))
}

// Load applies login ownership even for outgoing files. Repeated references
// spend their size each time. For folders the budget covers expanded bytes.
func (s *Transfers) Load(ctx context.Context, owner, id string, folder bool, remaining int64) ([]domain.TransferFile, error) {
	t, err := s.store.LiveTransfer(ctx, id)
	if errors.Is(err, domain.ErrTransferGone) || err == nil && (owner == "" || owner != t.Owner) {
		return nil, missingTransfer(id)
	}
	if err != nil {
		return nil, err
	}
	if t.Folder && !folder {
		return nil, identity.Reject(400, "upload_is_a_folder", `This upload is a folder, and this field takes one file. Call prepare.upload without "folder" and send one file.`)
	}
	if !t.Folder && folder {
		return nil, identity.Reject(400, "upload_is_one_file", `This upload is one file, and this field takes a folder. Call prepare.upload with "folder": true and send the folder, or name each file: {"<name>": "<id>"}.`)
	}
	if t.Received.IsZero() {
		return nil, identity.Reject(400, "upload_not_received", "Upload "+id+" was prepared but no file reached this server. The shell may be sandboxed or blocked from this host. Send it again before "+TransferTime(t.LinkExpiry())+", or prepare again.")
	}
	remaining = min(remaining, s.limits.Bytes)
	if remaining < 0 || !folder && t.Size > remaining {
		return nil, s.requestLimit()
	}
	data, err := s.read(ctx, t)
	if err != nil {
		return nil, err
	}
	if folder {
		return s.unpack(ctx, data, remaining)
	}
	return []domain.TransferFile{{Path: t.Name, Name: t.Name, Media: t.Media, Data: data}}, nil
}

func badArchive(message string) error {
	return identity.Reject(400, "upload_archive_invalid", "The folder's zip cannot be unpacked: "+message+".")
}

// Members are logical field names. They never become local filesystem paths.
func (s *Transfers) unpack(ctx context.Context, data []byte, remaining int64) ([]domain.TransferFile, error) {
	folder, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, badArchive("the file is not a zip archive")
	}
	var files []domain.TransferFile
	for _, item := range folder.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := strings.ReplaceAll(item.Name, "\\", "/")
		if strings.HasSuffix(name, "/") {
			continue
		}
		if len(files) >= 1000 {
			return nil, badArchive("archive is over the limit of 1000 entries")
		}
		if item.Flags&1 != 0 {
			return nil, badArchive(name + ": a member is encrypted")
		}
		src, err := item.Open()
		if err != nil {
			return nil, badArchive(name + ": a member cannot be read")
		}
		content, err := io.ReadAll(io.LimitReader(src, remaining+1))
		if closeErr := src.Close(); err == nil {
			err = closeErr
		}
		if int64(len(content)) > remaining {
			return nil, s.requestLimit()
		}
		if err != nil {
			return nil, badArchive(name + ": a member cannot be read")
		}
		remaining -= int64(len(content))
		files = append(files, domain.TransferFile{Path: name, Name: path.Base(name), Media: "application/octet-stream", Data: content})
	}
	return files, nil
}

// TransferInputs resolves the files or folders referenced by a single OpenAPI
// request under a shared ownership, concurrency, and expanded byte budget.
type TransferInputs struct {
	Transfers *Transfers
	Owner     string
	remaining int64
	release   func()
}

func (u *TransferInputs) Close() {
	if u.release != nil {
		u.release()
		u.release = nil
	}
}

func (u *TransferInputs) load(ctx context.Context, id string, folder bool) (any, error) {
	transfers := u.Transfers
	if transfers == nil {
		return nil, identity.Reject(503, "file_transfers_disabled", "File transfers are turned off on this server.")
	}
	if u.release == nil {
		release, err := transfers.Hold()
		if err != nil {
			return nil, err
		}
		u.release = release
		u.remaining = transfers.MaxBytes()
	}
	parts, err := transfers.Load(ctx, u.Owner, id, folder, u.remaining)
	if err != nil {
		return nil, err
	}
	byName := map[string]any{}
	for _, part := range parts {
		u.remaining -= int64(len(part.Data))
		input := domain.FileInput{Name: part.Name, Media: part.Media, Data: part.Data}
		if !folder {
			return input, nil
		}
		byName[part.Path] = input
	}
	return byName, nil
}

func (u *TransferInputs) Resolve(ctx context.Context, value any, folder bool) (any, error) {
	switch v := value.(type) {
	case string:
		return u.load(ctx, v, folder)
	case []any:
		for i := range v {
			item, err := u.Resolve(ctx, v[i], false)
			if err != nil {
				return nil, err
			}
			v[i] = item
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			item, err := u.Resolve(ctx, v[key], false)
			if err != nil {
				return nil, err
			}
			v[key] = item
		}
	}
	return value, nil
}
