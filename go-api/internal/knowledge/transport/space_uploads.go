package transport

import (
	"errors"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"io"
	"mime"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func (a API) registerSpaceUploads(mux *http.ServeMux) {
	mux.HandleFunc("POST "+serviceSpace+"/query-images", a.serviceProduct(a.uploadQueryImage))
	mux.HandleFunc("POST "+spaceRoot+"/uploads", a.consoleSpace(a.stageDocument, true))
	mux.HandleFunc("DELETE "+spaceRoot+"/uploads/{upload_id}", a.consoleSpace(a.abortStagedDocument, false))
	mux.HandleFunc("POST "+productSpace+"/documents", a.consoleProduct(a.createSpaceDocument, true))
	const sessions = productSpace + "/upload-sessions"
	mux.HandleFunc("POST "+sessions+"/{upload_session_id}/small-file", a.consoleProduct(a.uploadSmallFile, true))
	create := usecase.ProductWrite{Operation: "createUploadSession", Input: "UploadSessionCreatePayload", Reply: "UploadSessionCreateResponse", Idempotent: true}
	mux.HandleFunc("POST "+sessions, a.consoleProduct(a.productWrite("", 201, create), true))
	for _, route := range []struct{ path, op, input, reply string }{
		{"/parts/{part_number}/presign", "presignUploadSessionPart", "UploadPartPresignPayload", "PresignedUploadResponse"},
		{"/complete", "completeUploadSession", "UploadSessionCompletePayload", "UploadSessionMutationResponse"},
		{"/abort", "abortUploadSession", "UploadSessionAbortPayload", "UploadSessionMutationResponse"},
	} {
		cmd := usecase.ProductWrite{Operation: route.op, Input: route.input, Reply: route.reply}
		mux.HandleFunc("POST "+sessions+"/{upload_session_id}"+route.path, a.consoleProduct(a.productWrite("upload_session_id", 200, cmd), true))
	}
}
func spaceUploadReader(w http.ResponseWriter, r *http.Request) usecase.ReadSpaceUpload {
	return func(limit int64) (domain.SpaceUpload, error) {
		var empty domain.SpaceUpload
		maxRequest := limit + (64 << 10)
		if r.ContentLength > maxRequest {
			return empty, domain.SpaceRejection(413)
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
		file, fields, err := multipartInput(w, r, limit)
		if errors.Is(err, domain.ErrTooLarge) {
			return empty, domain.SpaceRejection(413)
		}
		if err != nil || len(fields) != 0 || file == nil || len(file.Data) == 0 {
			return empty, domain.ErrProductRejected
		}
		return domain.SpaceUpload{Filename: file.Name, ContentType: file.Media, Body: file.Data}, nil
	}
}

func (a API) uploadSmallFile(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	out, err := a.Service.UploadSpaceFile(r.Context(), t, r.PathValue("upload_session_id"), spaceUploadReader(w, r))
	return respond(w, 200, out, err)
}

func (a API) stageDocument(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	u, err := a.Service.StageDocument(r.Context(), domain.Scope{Tenant: user.ID, Account: user.AccountID}, spaceUploadReader(w, r))
	if err != nil {
		return err
	}
	return respond(w, 201, object{"id": u.ID, "status": u.Status, "file_name": u.Name, "content_type": u.Media, "size_bytes": u.Size, "expires_at": u.Expires.UTC().Format("2006-01-02T15:04:05.000000")}, nil)
}
func (a API) abortStagedDocument(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	if err := a.Service.AbortStagedDocument(r.Context(), domain.StageKey{Tenant: user.ID, Account: user.AccountID, ID: r.PathValue("upload_id")}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a API) createSpaceDocument(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	if isProductJSON(r) {
		body, err := productBody(w, r)
		if err != nil {
			return err
		}
		out, err := a.Service.ClaimStagedDocument(r.Context(), t, body)
		return respond(w, 202, out, err)
	}
	out, err := a.Service.UploadSpaceFile(r.Context(), t, "", spaceUploadReader(w, r))
	return respond(w, 202, out, err)
}

func (a API) uploadQueryImage(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	// The service contract reads the first file, including an empty filename.
	// Parse the original disposition so path components cannot be discarded.
	r.Body = http.MaxBytesReader(w, r.Body, usecase.QueryImageLimit+(64<<10))
	reader, err := r.MultipartReader()
	if err == nil {
		for {
			part, err := reader.NextRawPart()
			if err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					return domain.ProductViolation(413, "queryImages", "QUERY_IMAGE_TOO_LARGE")
				}
				break
			}
			if part.FormName() != "file" {
				continue
			}
			_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			name, present := params["filename"]
			if err != nil || !present {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(part, usecase.QueryImageLimit+1))
			if err != nil {
				var large *http.MaxBytesError
				if !errors.As(err, &large) {
					return domain.ErrProductRequest
				}
				return domain.ProductViolation(413, "queryImages", "QUERY_IMAGE_TOO_LARGE")
			}
			out, err := a.Service.UploadQueryImage(r.Context(), t, domain.FileInput{Name: name, Media: part.Header.Get("Content-Type"), Data: data})
			return respond(w, 201, out, err)
		}
	}
	return domain.ProductViolation(400, "file", "missing")
}
