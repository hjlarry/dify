package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func (a API) registerSpaceUploads(mux *http.ServeMux) {
	const sessions = productSpace + "/upload-sessions"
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
