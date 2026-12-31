package blob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type supabaseBucket struct {
	base          url.URL
	bucket, token string
	client        *http.Client
}

func openSupabase(ctx context.Context) (Store, error) {
	u, err := url.Parse(os.Getenv("SUPABASE_URL"))
	name, token := os.Getenv("SUPABASE_BUCKET_NAME"), os.Getenv("SUPABASE_API_KEY")
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !loopbackHTTP(u) || validate(ctx, name) != nil || strings.Contains(name, "/") || token == "" {
		return nil, errors.New("invalid Supabase storage settings")
	}
	s := supabaseBucket{*u.JoinPath("storage/v1"), name, token, &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	// The original adapter creates a missing bucket at startup. A concurrent
	// worker may win this race. Re-read the bucket before trusting the result.
	if err := s.checkBucket(ctx); errors.Is(err, fs.ErrNotExist) {
		err = s.json(ctx, http.MethodPost, "bucket", map[string]any{"id": name, "name": name, "public": false}, nil)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if err = s.checkBucket(ctx); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return bucketStore{"supabase", s}, nil
}

func (s supabaseBucket) checkBucket(ctx context.Context) error {
	var info struct {
		ID     string
		Public *bool
	}
	if err := s.json(ctx, http.MethodGet, "bucket/"+s.bucket, nil, &info); err != nil {
		return err
	}
	if info.ID != s.bucket || info.Public == nil || *info.Public {
		return errors.New("Supabase storage requires a private bucket")
	}
	return nil
}

func (s supabaseBucket) send(ctx context.Context, method, path string, src io.Reader, contentType string, length int64, upsert string) (*http.Response, error) {
	target := s.base
	target.Path += "/" + path
	target.RawPath = ""
	// A non-nil reader with length zero would enable chunked encoding.
	if length == 0 {
		src = nil
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), src)
	if err != nil {
		return nil, errors.New("invalid Supabase storage request")
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("apikey", s.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if upsert != "" {
		req.Header.Set("x-upsert", upsert)
	}
	req.ContentLength = length
	res, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Supabase storage unavailable")
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	var reason struct{ Code, Error string }
	_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&reason)
	switch {
	case res.StatusCode == 401 || res.StatusCode == 403:
		return nil, fs.ErrPermission
	case res.StatusCode >= 500:
		return nil, errors.New("Supabase storage unavailable")
	// Storage API can report HTTP 400 with a 409 Duplicate in the body.
	case reason.Error == "Duplicate" || reason.Error == "ResourceAlreadyExists" ||
		reason.Code == "KeyAlreadyExists" || reason.Code == "BucketAlreadyExists":
		return nil, fs.ErrExist
	case reason.Code == "NoSuchBucket":
		if strings.HasPrefix(path, "bucket/") {
			return nil, fs.ErrNotExist
		}
	case reason.Code == "NoSuchKey" || reason.Code == "NoSuchObject" || res.StatusCode == 404 || reason.Error == "not_found":
		return nil, fs.ErrNotExist
	}
	return nil, errors.New("Supabase storage operation failed")
}

func (s supabaseBucket) json(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	var length int64
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
		length = int64(len(data))
	}
	res, err := s.send(ctx, method, path, body, "application/json", length, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if output == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(output); err != nil {
		return errors.New("invalid Supabase storage response")
	}
	return nil
}

func (s supabaseBucket) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	start, err := src.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	end, err := src.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err = src.Seek(start, io.SeekStart); err != nil {
		return err
	}
	if end < start {
		return errors.New("invalid Supabase upload size")
	}
	upsert := "true"
	if create {
		upsert = "false"
	}
	res, err := s.send(ctx, http.MethodPost, "object/"+s.bucket+"/"+key, checkedReader{ctx, src}, "application/octet-stream", end-start, upsert)
	if err != nil {
		return err
	}
	return res.Body.Close()
}
func (s supabaseBucket) size(ctx context.Context, key string) (int64, error) {
	var obj struct{ Size *int64 }
	if err := s.json(ctx, http.MethodGet, "object/info/"+s.bucket+"/"+key, nil, &obj); err != nil {
		return 0, err
	}
	if obj.Size == nil || *obj.Size < 0 {
		return 0, errors.New("invalid Supabase object size")
	}
	return *obj.Size, nil
}
func (s supabaseBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	res, err := s.send(ctx, http.MethodGet, "object/"+s.bucket+"/"+key, nil, "", 0, "")
	if err != nil {
		return nil, 0, err
	}
	return res.Body, res.ContentLength, nil
}
func (s supabaseBucket) remove(ctx context.Context, key string) error {
	return s.json(ctx, http.MethodDelete, "object/"+s.bucket, map[string][]string{"prefixes": {key}}, nil)
}

func (s supabaseBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	pending := []string{strings.TrimSuffix(prefix, "/")}
	const limit = 100
	for len(pending) > 0 {
		folder := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		seen := map[string]bool{}
		for offset := 0; ; offset += limit {
			var page []struct {
				Name string
				ID   json.RawMessage
			}
			query := map[string]any{"prefix": folder, "limit": limit, "offset": offset, "sortBy": map[string]string{"column": "name", "order": "asc"}}
			if err := s.json(ctx, http.MethodPost, "object/list/"+s.bucket, query, &page); err != nil {
				return err
			}
			if page == nil || len(page) > limit {
				return ErrKey
			}
			keys := make([]string, 0, len(page))
			for _, entry := range page {
				if !fs.ValidPath(entry.Name) || entry.Name == "." || strings.ContainsAny(entry.Name, "/\\\x00") || len(entry.ID) == 0 {
					return ErrKey
				}
				key := folder + "/" + entry.Name
				if string(entry.ID) == "null" {
					if seen[key+"/"] {
						return ErrKey
					}
					seen[key+"/"] = true
					if recursive {
						pending = append(pending, key)
					}
					continue
				}
				var id string
				if json.Unmarshal(entry.ID, &id) != nil || id == "" || seen[key] {
					return ErrKey
				}
				seen[key] = true
				keys = append(keys, key)
			}
			if err := visit(keys); err != nil {
				return err
			}
			if len(page) < limit {
				break
			}
		}
	}
	return ctx.Err()
}
