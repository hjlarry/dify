package transport

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func TestDeploymentFileEarlyLimit(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "test.PNG")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(make([]byte, 4<<20)); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/files/appdeploy/produced", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	files := usecase.Files{Limits: domain.UploadLimits{File: 15, Image: 1}}
	size := body.Len()
	_, _, err = readLimitedMultipart(httptest.NewRecorder(), req, 15<<20, false, func(name, media string) int64 { return files.DeploymentLimit(name, media, true) })
	// The multipart reader buffers a small amount beyond the requested byte.
	if !errors.Is(err, domain.ErrTooLarge) || size-body.Len() > (1<<20)+(8<<10) {
		t.Fatal(err, size-body.Len())
	}
	if files.DeploymentLimit("no-extension", "image/jpeg", true) != 1<<20 || files.DeploymentLimit("no-extension", "image/jpeg", false) != 15<<20 {
		t.Fatal("incorrect MIME fallback")
	}
}
