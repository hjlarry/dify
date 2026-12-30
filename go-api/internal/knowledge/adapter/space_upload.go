package adapter

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func setUploadBody(req *http.Request, op domain.ProductOperation, file domain.SpaceUpload) error {
	if len(file.Body) == 0 {
		return domain.ErrProductRejected
	}
	if int64(len(file.Body)) > op.MaxRequest {
		return domain.SpaceRejection(413)
	}
	req.ContentLength = int64(len(file.Body))
	req.GetBody = nil
	if op.Transport == "binary" {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Body = io.NopCloser(bytes.NewReader(file.Body))
		return nil
	}
	for _, v := range []string{file.Filename, file.ContentType} {
		if strings.TrimSpace(v) == "" || !utf8.ValidString(v) || utf8.RuneCountInString(v) > 255 || strings.ContainsAny(v, "\x00\r\n") {
			return domain.ErrProductRejected
		}
	}
	// Keep the form envelope separate so the bounded upload does not need
	// a second file-sized allocation when sent to the external engine.
	var envelope bytes.Buffer
	writer := multipart.NewWriter(&envelope)
	header := textproto.MIMEHeader{}
	name := strings.NewReplacer(`\`, `\\`, `"`, "%22").Replace(file.Filename)
	header.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	header.Set("Content-Type", file.ContentType)
	if _, err := writer.CreatePart(header); err != nil {
		return domain.ErrProductRejected
	}
	split := envelope.Len()
	if err := writer.Close(); err != nil {
		return domain.ErrProductRejected
	}
	raw := envelope.Bytes()
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.ContentLength += int64(len(raw))
	req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw[:split]), bytes.NewReader(file.Body), bytes.NewReader(raw[split:])))
	return nil
}
