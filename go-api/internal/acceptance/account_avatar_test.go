package acceptance_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAccountAvatarJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	var imageData, request bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	form := multipart.NewWriter(&request)
	part, err := form.CreatePart(textproto.MIMEHeader{"Content-Type": {"image/png"}, "Content-Disposition": {`form-data; name="file"; filename="face.png"`}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(imageData.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	raw := d.Do("POST", "/console/api/files/upload", form.FormDataContentType(), &request, 201)
	var out object
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	id := out["id"].(string)
	etag := strconv.Quote(id)
	signed := d.JSON("GET", "account/avatar?avatar="+id, nil, 200)["avatar_url"].(string)
	if data := d.Do("GET", strings.TrimPrefix(signed, d.URL), "", nil, 200); !bytes.Equal(data, imageData.Bytes()) {
		t.Fatal("signed preview")
	}
	url := d.URL + "/console/api/accounts/" + d.Account + "/avatars/" + id
	check := func(client *http.Client, method, tag string, status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil || r.StatusCode != status {
			t.Fatalf("status %d wanted %d: %v %q", r.StatusCode, status, err, data)
		}
		if status == 404 && r.Header.Get("Cache-Control") != "private, no-store" {
			t.Error(r.Header)
		}
		if status == 200 || status == 304 {
			if r.Header.Get("ETag") != etag || r.Header.Get("Cache-Control") != "private, max-age=300, must-revalidate" {
				t.Error(r.Header)
			}
			if status == 200 && (r.ContentLength != int64(imageData.Len()) || r.Header.Get("Content-Type") != "image/png") {
				t.Error(r.Header)
			}
			if method == "HEAD" || status == 304 {
				if len(data) != 0 {
					t.Error("unexpected body")
				}
			} else if !bytes.Equal(data, imageData.Bytes()) {
				t.Error("avatar bytes")
			}
		}
	}
	check(d.Client, "GET", "", 404)
	if p := d.JSON("PATCH", "account/profile", object{"avatar": id}, 200); p["avatar_url"] != url {
		t.Fatal(p)
	}
	check(d.Client, "GET", "", 200)
	check(http.DefaultClient, "GET", etag, 401)
	check(http.DefaultClient, "HEAD", etag, 401)
	pgtest.Exec(t, db, `update upload_files set name='mismatch.svg' where id=$1`, id)
	check(d.Client, "GET", etag, 404)
	pgtest.Exec(t, db, `update upload_files set name='face.png' where id=$1`, id)
	// The reader can have no workspace of their own.
	pgtest.Exec(t, db, `delete from tenant_account_joins where account_id=$1`, d.Account)
	pgtest.Exec(t, db, `update accounts set status='uninitialized' where id=$1`, d.Account)
	check(d.Client, "GET", "", 200)
	var key string
	if err := db.QueryRow(t.Context(), `select key from upload_files where id=$1`, id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(d.dir, "storage", key)
	if err = os.Rename(file, file+".offline"); err != nil {
		t.Fatal(err)
	}
	check(d.Client, "HEAD", "", 200)
	check(d.Client, "GET", etag, 304)
	check(d.Client, "HEAD", `"other", W/`+etag, 304)
	pgtest.Exec(t, db, `update accounts set avatar=$1 where id=$2`, uuid.NewString(), d.Account)
	check(d.Client, "GET", etag, 404)
}
