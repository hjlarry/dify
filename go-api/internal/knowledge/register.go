package knowledge

import (
	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/http"
	"os"

	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

type Dependencies struct {
	External domain.ExternalGateway
	Models   usecase.Models
	Tags     app.Tags
}

func Register(mux *http.ServeMux, storage *db.Connections, auth *accounts.Console, required func(http.HandlerFunc) http.HandlerFunc, deps Dependencies) *usecase.Service {
	if deps.External == nil {
		deps.External = adapter.NewExternalClient()
	}
	s := &usecase.Service{External: deps.External, Auth: auth, Store: &repo.Store{Pool: storage.PG, VectorPrefix: os.Getenv("VECTOR_INDEX_NAME_PREFIX")}, Models: deps.Models, Tags: deps.Tags}
	transport.API{Service: s, Required: required}.Register(mux)
	return s
}
