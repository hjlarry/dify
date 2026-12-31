package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) sendOwnerCode(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	b, ok := httpserver.ReadOpenBody(w, r, "OwnerTransferEmailPayload", bodyLimit)
	if !ok {
		return
	}
	language := b.String("language", false, 0)
	if !b.ValidFields(w) {
		return
	}
	var lang string
	if language != nil {
		lang = *language
	}
	ip := httpserver.ParseTrustedProxies(c.Auth.Config.TrustedProxyCIDRs).ClientIP(r)
	if ip == "" {
		ip = httpserver.RemoteIP(r)
	}
	token, err := c.Auth.SendOwnerCode(r.Context(), sc, ip, lang)
	w.Header().Set("Cache-Control", "no-store")
	respond(w, map[string]string{"result": "success", "data": token}, err)
}

func (c Console) checkOwnerCode(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	b, ok := httpserver.ReadOpenBody(w, r, "OwnerTransferCheckPayload", bodyLimit)
	if !ok {
		return
	}
	code, token := b.String("code", true, 0), b.String("token", true, 0)
	if !b.ValidFields(w) {
		return
	}
	email, next, err := c.Auth.VerifyOwnerCode(r.Context(), sc, *token, *code)
	w.Header().Set("Cache-Control", "no-store")
	respond(w, map[string]any{"is_valid": true, "token": next, "email": email}, err)
}

func (c Console) transferOwner(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	b, ok := httpserver.ReadOpenBody(w, r, "OwnerTransferPayload", bodyLimit)
	if !ok {
		return
	}
	token := b.String("token", true, 0)
	if !b.ValidFields(w) {
		return
	}
	err := c.Auth.TransferOwner(r.Context(), sc, r.PathValue("member_id"), *token)
	respond(w, map[string]string{"result": "success"}, err)
}
