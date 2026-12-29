package httpserver

import (
	"crypto/subtle"
	"net/http"
)

// PluginInner authenticates both plugin-daemon and dify-agent requests.
// Keep missing configuration and a failed lookup indistinguishable.
func PluginInner(key string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		keys := r.Header.Values("X-Inner-Api-Key")
		if key == "" || len(keys) != 1 || subtle.ConstantTimeCompare([]byte(key), []byte(keys[0])) != 1 {
			WriteJSON(w, http.StatusNotFound, map[string]string{"error": "Endpoint not found"})
			return
		}
		next(w, r)
	}
}
