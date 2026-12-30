package transport

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const devicePath = oauthEndpoints + "/device/"

func (o *OpenAPI) registerDevices(mux *http.ServeMux) {
	mux.HandleFunc("POST "+devicePath+"code", o.deviceCode)
	mux.HandleFunc("POST "+devicePath+"token", o.deviceToken)
	mux.HandleFunc("GET "+devicePath+"lookup", o.deviceLookup)
	mux.HandleFunc("POST "+devicePath+"approve", o.browserApproval(o.deviceDecision))
	mux.HandleFunc("POST "+devicePath+"deny", o.browserApproval(o.deviceDecision))
}

func (c Console) authIP(r *http.Request) string {
	return cmp.Or(httpserver.ParseTrustedProxies(c.Auth.Config.TrustedProxyCIDRs).ClientIP(r), remoteIP(r))
}

func (c Console) deviceLimit(w http.ResponseWriter, r *http.Request, bucket string, limit int, window time.Duration) bool {
	delay, err := c.Auth.Sessions.Reserve(r.Context(), bucket, limit, window)
	if err != nil {
		WriteError(w, err)
		return false
	}
	if delay > 0 {
		httpserver.WriteError(w, 429, "too_many_requests", "rate_limited")
		return false
	}
	return true
}
func (c Console) deviceStartLimit(w http.ResponseWriter, r *http.Request, ip string) bool {
	return c.deviceLimit(w, r, "ip:ip:"+cmp.Or(ip, "unknown"), cmp.Or(c.Auth.Config.DeviceStartsPerIP, 60), time.Hour)
}

func deviceError(w http.ResponseWriter, err error) {
	var rejection *domain.Rejection
	if errors.As(err, &rejection) {
		httpserver.WriteJSON(w, rejection.Status, map[string]string{"error": rejection.Code})
		return
	}
	httpserver.WriteError(w, 500, "internal_server_error", "Internal Server Error")
}

// These endpoints report validation errors as 400 and ignore extra fields.
// Never interpolate raw credentials in the validation text.
func deviceInput(w http.ResponseWriter, r *http.Request, required ...string) map[string]string {
	var fields map[string]any
	if r.Method == http.MethodGet {
		fields = map[string]any{}
		for k, values := range r.URL.Query() {
			fields[k] = values[0]
		}
	} else if isJSON(r.Header.Get("Content-Type")) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			httpserver.WriteError(w, 413, "request_entity_too_large", "Request body too large.")
			return nil
		}
		if json.Unmarshal(data, &fields) != nil {
			fields = nil
		}
	}
	values := make(map[string]string, len(required))
	var problems []string
	for _, name := range required {
		if raw, present := fields[name]; !present {
			problems = append(problems, name+": Field required")
		} else if s, ok := raw.(string); !ok {
			problems = append(problems, name+": Input should be a valid string")
		} else {
			values[name] = s
		}
	}
	if len(problems) > 0 {
		httpserver.WriteError(w, 400, "bad_request", strings.Join(problems, "; "))
		return nil
	}
	return values
}

func (o *OpenAPI) deviceCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := o.authIP(r)
	if !o.deviceStartLimit(w, r, ip) {
		return
	}
	values := deviceInput(w, r, "client_id", "device_label")
	if values == nil {
		return
	}
	result, err := o.Auth.StartDevice(r.Context(), values["client_id"], values["device_label"], ip, o.mcpURLs(r).console)
	if err != nil {
		deviceError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}

func (o *OpenAPI) deviceToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	values := deviceInput(w, r, "device_code", "client_id")
	if values == nil {
		return
	}
	// Like the release, polling is keyed by the high-entropy device code.
	payload, err := o.Auth.PollDevice(r.Context(), values["device_code"], o.authIP(r))
	if err != nil {
		deviceError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, payload)
}

func (o *OpenAPI) deviceLookup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !o.deviceLimit(w, r, "ip:ip:"+cmp.Or(o.authIP(r), "unknown"), 60, 5*time.Minute) {
		return
	}
	values := deviceInput(w, r, "user_code")
	if values == nil {
		return
	}
	result, err := o.Auth.LookupDevice(r.Context(), values["user_code"])
	if err != nil {
		deviceError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}

func (o *OpenAPI) deviceDecision(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if o.Auth.Config.DisableBearer {
		httpserver.WriteError(w, 503, "unknown", "Internal Server Error")
		return
	}
	session := domain.OAuthDigest(o.cookie(r, "access_token"))
	if !o.deviceLimit(w, r, "session:session:"+session, cmp.Or(o.Auth.Config.DeviceApprovalsPerSession, 10), time.Hour) {
		return
	}
	values := deviceInput(w, r, "user_code")
	if values == nil {
		return
	}
	var err error
	status := domain.DeviceDenied
	if r.URL.Path == devicePath+"approve" {
		subject, _ := domain.Console(r.Context())
		status = domain.DeviceApproved
		err = o.Auth.ApproveDevice(r.Context(), subject, values["user_code"])
	} else {
		err = o.Auth.DenyDevice(r.Context(), values["user_code"])
	}
	if err != nil {
		deviceError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]string{"status": status})
}
