package nodes

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (opt HTTPOptions) outputs(ctx context.Context, u *url.URL, res *http.Response) (engine.Fields, error) {
	headers := engine.Fields{}
	for k, values := range res.Header {
		headers[strings.ToLower(k)] = strings.Join(values, ", ")
	}
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	disposition, params, _ := mime.ParseMediaType(res.Header.Get("Content-Disposition"))
	sample, err := io.ReadAll(io.LimitReader(res.Body, 1024))
	if err != nil {
		return nil, &engine.NodeError{Type: "HttpRequestNodeError", Message: "Cannot read response", Uncertain: true}
	}
	binary := disposition == "attachment" || params["filename"] != "" || binaryMedia(media, sample)
	kind, limit := "Text", opt.MaxTextSize
	if binary {
		kind, limit = "File", opt.MaxBinarySize
	}
	if res.ContentLength > limit && res.Request != nil && res.Request.Method != "HEAD" {
		return nil, httpError("ResponseSizeError", fmt.Sprintf("%s size is too large, max size is %.2f MB, but current size is %s.", kind, float64(limit)/(1<<20), readableSize(res.ContentLength)))
	}
	rest, err := io.ReadAll(io.LimitReader(res.Body, limit-int64(len(sample))+1))
	if err != nil {
		return nil, &engine.NodeError{Type: "HttpRequestNodeError", Message: "Cannot read response", Uncertain: true}
	}
	data := append(sample, rest...)
	if int64(len(data)) > limit {
		return nil, httpError("ResponseSizeError", fmt.Sprintf("%s size is too large, max size is %.2f MB.", kind, float64(limit)/(1<<20)))
	}
	files := []engine.File{}
	body := ""
	if binary {
		if opt.Files == nil {
			return nil, httpError("FileFetchError", "file storage unavailable")
		}
		name := params["filename"]
		if name != "" {
			if guessed, _, _ := mime.ParseMediaType(mime.TypeByExtension(path.Ext(name))); guessed != "" {
				media = guessed
			}
		} else {
			name = path.Base(u.Path)
		}
		name = path.Base(strings.ReplaceAll(name, "\\", "/"))
		if name == "." || name == ".." || name == "/" || name == "" {
			name = "download"
		}
		if media == "" {
			media = "application/octet-stream"
		}
		file, err := opt.Files.Store(ctx, name, media, data)
		if err != nil {
			return nil, &engine.NodeError{Type: "FileFetchError", Message: "failed to save response file", Uncertain: true}
		}
		files = append(files, file)
	} else {
		body = strings.ToValidUTF8(string(data), "�")
	}
	attachments, err := engine.Typed(engine.ArrayFile, files)
	if err != nil {
		return nil, err
	}
	return engine.Fields{"status_code": res.StatusCode, "body": body, "headers": headers, "files": attachments}, nil
}

func binaryMedia(media string, head []byte) bool {
	primary, _, _ := strings.Cut(media, "/")
	switch primary {
	case "image", "audio", "video":
		return true
	case "application":
		for _, part := range []string{"json", "xml", "javascript", "x-www-form-urlencoded", "yaml", "graphql"} {
			if strings.Contains(media, part) {
				return false
			}
		}
		if utf8.Valid(head) {
			for _, marker := range []string{"{", "[", "<", "function", "var ", "const ", "let "} {
				if bytes.Contains(head, []byte(marker)) {
					return false
				}
			}
		}
		return true
	}
	return false
}

func readableSize(n int64) string {
	if n < 1<<10 {
		return fmt.Sprintf("%d bytes", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.2f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.2f MB", float64(n)/(1<<20))
}
