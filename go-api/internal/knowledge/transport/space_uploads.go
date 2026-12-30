package transport

import (
	"errors"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func (a API) registerSpaceUploads(mux *http.ServeMux) {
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
