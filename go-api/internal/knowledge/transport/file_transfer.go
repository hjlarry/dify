package transport

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) RegisterOpenAPI(mux *http.ServeMux, handle func(string, identity.OpenPolicy, func(http.ResponseWriter, *http.Request, identity.OpenCaller))) {
	if a.Service.Auth.Config.DisableOpenAPI {
		return
	}
	a.registerOpenKnowledge(handle)
	handle("prepare.upload", identity.OpenPolicy{Personal: true, Grant: true, Resource: true, External: true}, a.prepareTransfer)
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /openapi/v1/transfers/{transfer_id}", a.transferBytes)
	}
}

func (a API) transfersEnabled(w http.ResponseWriter) bool {
	if a.Service.Transfers != nil {
		return true
	}
	httpserver.WriteJSON(w, 503, object{"code": "file_transfers_disabled", "status": 503, "message": "File transfers are turned off on this server.", "hint": "Ask an admin to turn on OPENAPI_MCP_ENABLED."})
	return false
}

// The upload address is quoted inside both shell commands. Only include
// the request's authority if it is safe in both shell syntaxes.
var transferHost = regexp.MustCompile(`^[A-Za-z0-9.\[\]:_-]+$`)

func uploadCommands(link string, folder bool) object {
	if folder {
		return object{
			"sh":         `(cd "<folder>" && zip -r -q - .) | curl -sS -F "file=@-;filename=upload.zip" "` + link + `"`,
			"powershell": `Compress-Archive -Path "<folder>\*" -DestinationPath upload.zip -Force; curl.exe -sS -F "file=@upload.zip" "` + link + `"`,
		}
	}
	return object{"sh": `curl -sS -F "file=@<path to the file>" "` + link + `"`, "powershell": `curl.exe -sS -F "file=@<path to the file>" "` + link + `"`}
}

func (a API) prepareTransfer(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	if !a.transfersEnabled(w) {
		return
	}
	b, ok := httpserver.ReadOpenBody(w, r, "UploadPreparePayload", 1<<20)
	if !ok {
		return
	}
	folder := b.BoolDefault("folder", false)
	if !b.Valid(w) {
		return
	}
	if !transferHost.MatchString(r.Host) {
		httpserver.WriteError(w, 400, "bad_request", "Invalid host.")
		return
	}
	service := a.Service.Transfers
	ticket, err := service.Prepare(r.Context(), c.TransferOwner(), folder)
	if err != nil {
		writeError(w, err)
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	link := scheme + "://" + r.Host + "/openapi/v1/transfers/" + ticket.ID + "?token=" + ticket.Token
	limits := object{}
	for _, kind := range []string{"image", "audio", "video", "other"} {
		limits[kind] = min(int64(a.Service.Files.Limits.SizeLimit(kind))<<20, service.MaxBytes())
	}
	httpserver.WriteJSON(w, 201, object{"id": ticket.ID, "upload_url": link, "upload_commands": uploadCommands(link, folder),
		"upload_before": usecase.TransferTime(ticket.LinkExpiry()), "expires_at": usecase.TransferTime(ticket.Expires), "max_bytes": service.MaxBytes(), "app_file_max_bytes": limits})
}

func (a API) transferBytes(w http.ResponseWriter, r *http.Request) {
	if !a.transfersEnabled(w) {
		return
	}
	s := a.Service.Transfers
	id, token := r.PathValue("transfer_id"), r.URL.Query().Get("token")
	direction := "out"
	if r.Method == "POST" {
		direction = "in"
	}
	if _, err := s.Open(r.Context(), id, token, direction); err != nil {
		writeError(w, err)
		return
	}
	release, err := s.Hold()
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeError(w, err)
		return
	}
	defer release()
	w.Header().Set("Cache-Control", "no-store")
	if direction == "out" {
		t, data, err := s.Download(r.Context(), id, token)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+strings.ReplaceAll(url.QueryEscape(t.Name), "+", "%20"))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", strconv.FormatInt(t.Size, 10))
		_, _ = w.Write(data)
		return
	}
	f, err := readTransfer(w, r, s)
	if err != nil {
		writeError(w, err)
		return
	}
	t, err := s.Receive(r.Context(), id, token, f)
	if err != nil {
		writeError(w, err)
		return
	}
	next := `Put this id in a file field of the operation you call next, such as "files": {"<variable name>": "<id>"}.`
	if t.Folder {
		next = `Put this id where a folder goes: as the whole of a field that takes one, such as "files": "<id>".`
	}
	httpserver.WriteJSON(w, 200, object{"id": t.ID, "name": t.Name, "size": t.Size, "sha256": t.Digest, "expires_at": usecase.TransferTime(t.Expires), "next": next})
}

func readTransfer(w http.ResponseWriter, r *http.Request, s *usecase.Transfers) (domain.TransferFile, error) {
	var f domain.TransferFile
	bad := identity.Reject(400, "bad_request", "Send exactly one file part.")
	limit := s.MaxBytes() + 1024
	if r.ContentLength > limit {
		return f, s.TooLarge()
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	reader, err := r.MultipartReader()
	if err != nil {
		return f, bad
	}
	part, err := reader.NextPart()
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return f, s.TooLarge()
	}
	if err != nil || part.FileName() == "" || part.FormName() == "" {
		return f, bad
	}
	f.Name = part.FileName()
	f.Media, _, _ = mime.ParseMediaType(part.Header.Get("Content-Type"))
	if f.Media == "" {
		f.Media = "application/octet-stream"
	}
	f.Data, err = io.ReadAll(io.LimitReader(part, s.MaxBytes()+1))
	if errors.As(err, &large) || int64(len(f.Data)) > s.MaxBytes() {
		return f, s.TooLarge()
	}
	if err != nil {
		return f, bad
	}
	if _, err = reader.NextPart(); err != io.EOF {
		if errors.As(err, &large) {
			return f, s.TooLarge()
		}
		return f, bad
	}
	return f, nil
}
