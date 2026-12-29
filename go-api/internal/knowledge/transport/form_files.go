package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type RemoteFiles interface {
	Info(context.Context, string) (domain.Object, error)
	Fetch(context.Context, string, domain.UploadLimits) (domain.FileInput, error)
}

type FormUploads interface {
	ResolveFormUpload(context.Context, string) (domain.FormUpload, error)
	AttachFormFile(context.Context, string, domain.FormUpload, string) error
}

func (a AppFiles) FormUpload(grants FormUploads) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := strings.Fields(r.Header.Get("Authorization"))
		if len(auth) != 2 {
			httpserver.WriteError(w, 401, "upload_token_required", "Upload token is required.")
			return
		}
		token := auth[1]
		if !strings.EqualFold(auth[0], "Bearer") || !strings.HasPrefix(token, "hitl_upload_") {
			httpserver.WriteError(w, 400, "malformed_upload_token", "The upload token is malformed.")
			return
		}
		ctx := r.Context()
		g, err := grants.ResolveFormUpload(ctx, token)
		if err != nil {
			writeError(w, err)
			return
		}
		l := a.Files.Limits
		maxSize := int64(max(l.File, l.Image, l.Audio, l.Video)) << 20
		input, fields, err := readMultipart(w, r, maxSize, false)
		if err != nil {
			writeError(w, err)
			return
		}
		uri, remote := fields["url"]
		if remote {
			file, e := a.Remote.Fetch(ctx, uri, l)
			if e != nil {
				writeError(w, e)
				return
			}
			input = &file
		}
		if input == nil {
			writeError(w, domain.ErrNoFile)
			return
		}
		var u domain.Upload
		switch g.Role {
		case "account":
			u, err = a.Files.Save(ctx, domain.Scope{Tenant: g.Tenant, Account: g.User}, *input, false)
		case "end-user":
			u, err = a.Files.SaveVisitor(ctx, g.Tenant, g.App, g.User, *input, false)
		default:
			err = domain.ErrFormUpload
		}
		if err != nil {
			writeError(w, err)
			return
		}
		if err = grants.AttachFormFile(ctx, token, g, u.ID); err != nil {
			// Reclaim definite authorization failures. A connection error may have
			// happened after COMMIT, so it cannot justify deleting a linked object.
			var reject *identity.Rejection
			if errors.As(err, &reject) {
				_ = a.Files.Discard(ctx, u)
			}
			writeError(w, err)
			return
		}
		if !remote {
			httpserver.WriteJSON(w, 201, u.Response())
			return
		}
		url, err := a.Files.URL(u.ID, "file", false)
		if err != nil {
			writeError(w, err)
			return
		}
		httpserver.WriteJSON(w, 201, domain.Object{"id": u.ID, "name": u.Name, "size": u.Size, "extension": u.Extension,
			"url": url, "mime_type": u.Media, "created_by": u.Actor, "created_at": u.Created.Unix()})
	}
}
