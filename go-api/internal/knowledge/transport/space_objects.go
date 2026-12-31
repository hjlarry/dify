package transport

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const checksumHeader = "X-Knowledge-FS-Checksum-Sha256"

func (a API) spaceStorage(w http.ResponseWriter, r *http.Request, path string) error {
	f, ctx := a.Service.Files, r.Context()
	if path == "health" {
		ok := f.SpaceStorageHealthy(ctx)
		status := 200
		if !ok {
			status = 503
		}
		httpserver.WriteJSON(w, status, object{"ok": ok})
		return nil
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return domain.ErrSpaceObjectRequest
	}
	if path == "objects" {
		for k := range q {
			if k != "prefix" && k != "cursor" && k != "limit" {
				return domain.ErrSpaceObjectRequest
			}
		}
		var cursor *string
		if q.Has("cursor") {
			cursor = &q["cursor"][0]
		}
		limit := 100
		if q.Has("limit") {
			limit, err = strconv.Atoi(strings.TrimSpace(q.Get("limit")))
			if err != nil {
				return domain.ErrSpaceObjectRequest
			}
		}
		page, err := f.ListSpaceObjects(ctx, q.Get("prefix"), cursor, limit)
		return respond(w, 200, page, err)
	}
	if len(q) != 1 || !q.Has("key") {
		return domain.ErrSpaceObjectRequest
	}
	key := q.Get("key")
	switch {
	case path == "object/metadata":
		obj, err := f.SpaceObject(ctx, key)
		return respond(w, 200, obj, err)
	case r.Method == "DELETE":
		if err := f.DeleteSpaceObject(ctx, key); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	case r.Method == "PUT":
		return a.putSpaceObject(w, r, key)
	}
	var obj domain.SpaceObject
	var body io.ReadCloser
	if r.Method == "HEAD" {
		obj, err = f.SpaceObject(ctx, key)
	} else {
		obj, body, err = f.StreamSpaceObject(ctx, key)
	}
	if err != nil {
		return err
	}
	media := "application/octet-stream"
	if obj.ContentType != nil {
		media = *obj.ContentType
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("Content-Length", strconv.FormatInt(obj.Size, 10))
	w.Header().Set(checksumHeader, obj.Checksum)
	if body != nil {
		defer func() { _ = body.Close() }()
		w.WriteHeader(http.StatusOK)
		_, _ = io.CopyN(w, body, obj.Size)
	}
	return nil
}

func (a API) putSpaceObject(w http.ResponseWriter, r *http.Request, key string) error {
	const metaHeader = "X-Knowledge-FS-Metadata"
	const typeHeader = "X-Knowledge-FS-Content-Type"
	for _, name := range []string{metaHeader, typeHeader, checksumHeader} {
		if len(r.Header.Values(name)) > 1 {
			return domain.ErrSpaceObjectRequest
		}
	}
	optional := func(name string) *string {
		if rows := r.Header.Values(name); len(rows) > 0 {
			return &rows[0]
		}
		return nil
	}
	fields := map[string]string{}
	if raw := optional(metaHeader); raw != nil {
		if len(*raw) > 128<<10 {
			return domain.ErrSpaceObjectRequest
		}
		padded := strings.NewReplacer("-", "+", "_", "/").Replace(*raw) + strings.Repeat("=", (4-len(*raw)%4)%4)
		data, err := base64.StdEncoding.DecodeString(padded)
		if err != nil {
			return domain.ErrSpaceObjectRequest
		}
		fields, err = domain.SpaceMetadata(data)
		if err != nil {
			return err
		}
	}
	if r.ContentLength > domain.MaxSpaceObject {
		return domain.ErrSpaceObjectSize
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, domain.MaxSpaceObject+1))
	if err != nil {
		return domain.ErrSpaceObjectRequest
	}
	obj, err := a.Service.Files.PutSpaceObject(r.Context(), key, data, fields, optional(typeHeader), optional(checksumHeader))
	return respond(w, 200, obj, err)
}
