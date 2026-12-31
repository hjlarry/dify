package httpserver

import (
	"net/http"
	"regexp"
)

// The upload link is also quoted inside both shell command examples.
// Only include an authority that is safe in both syntaxes.
var transferHost = regexp.MustCompile(`^[A-Za-z0-9.\[\]:_-]+$`)

func TransferBase(w http.ResponseWriter, r *http.Request) string {
	if !transferHost.MatchString(r.Host) {
		WriteError(w, 400, "bad_request", "Invalid host.")
		return ""
	}
	return RequestOrigin(r) + "/openapi/v1/transfers/"
}
