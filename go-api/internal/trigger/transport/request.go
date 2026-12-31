package transport

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

func first(values url.Values) domain.Fields {
	fields := domain.Fields{}
	for name := range values {
		fields[name] = values.Get(name)
	}
	return fields
}

func parseRequest(w http.ResponseWriter, r *http.Request, limit int64) (domain.Request, error) {
	var in domain.Request
	if r.ContentLength > limit {
		return in, &http.MaxBytesError{Limit: limit}
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return in, err
	}
	in.Method = r.Method
	in.Headers = domain.Fields{"Host": r.Host}
	for name, values := range r.Header {
		in.Headers[name] = strings.Join(values, ",")
	}
	if r.ContentLength > 0 {
		in.Headers["Content-Length"] = strconv.FormatInt(r.ContentLength, 10)
	}
	in.Query = first(r.URL.Query())
	media := r.Header.Get("Content-Type")
	if media == "" {
		media = domain.JSON
	}
	base, _, _ := strings.Cut(media, ";")
	in.Media = strings.ToLower(strings.TrimSpace(base))
	in.Body = domain.Fields{}
	in.Attachments = map[string]domain.Attachment{}
	switch in.Media {
	case domain.JSON:
		if len(bytes.TrimSpace(raw)) > 0 {
			in.Body, err = domain.DecodeFields(raw)
		}
	case domain.Form:
		vals, parseErr := url.ParseQuery(string(raw))
		if parseErr != nil {
			return in, errtext.New("Invalid form data")
		}
		in.Body = first(vals)
	case domain.Multipart:
		_, params, parseErr := mime.ParseMediaType(media)
		if parseErr != nil || params["boundary"] == "" {
			return in, errtext.New("Invalid multipart body")
		}
		err = parseParts(multipart.NewReader(bytes.NewReader(raw), params["boundary"]), in)
	case domain.Binary:
		in.Body["raw"] = nil
		if len(raw) > 0 {
			typ, _, _ := mime.ParseMediaType(http.DetectContentType(raw))
			in.Attachments["raw"] = domain.Attachment{Media: typ, Data: raw}
			in.Body["raw"] = true
		}
	default:
		in.Body["raw"] = strings.ToValidUTF8(string(raw), "�")
	}
	return in, err
}

// Parse bounded bytes in memory. Only the first value for each field and
// each file is visible to the Python MultiDict views used by webhooks.
func parseParts(reader *multipart.Reader, in domain.Request) error {
	for count := 0; ; count++ {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errtext.New("Invalid multipart body")
		}
		if count >= 1000 {
			return errtext.New("Too many multipart fields")
		}
		name := part.FormName()
		if name == "" {
			continue
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return errtext.New("Invalid multipart body")
		}
		filename := part.FileName()
		if filename == "" {
			if _, set := in.Body[name]; !set {
				in.Body[name] = strings.ToValidUTF8(string(data), "�")
			}
			continue
		}
		if _, set := in.Attachments[name]; set {
			continue
		}
		media := part.Header.Get("Content-Type")
		if media == "" {
			media = mime.TypeByExtension(path.Ext(filename))
		}
		media, _, _ = mime.ParseMediaType(media)
		if media == "" {
			media = domain.Binary
		}
		in.Attachments[name] = domain.Attachment{Media: media, Data: data}
	}
}
