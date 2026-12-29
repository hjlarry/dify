package usecase

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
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
		src.Close()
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
