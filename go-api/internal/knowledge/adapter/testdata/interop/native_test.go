package interop

import (
	"os"
	"strconv"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// TestNativeVectorStore uses a new disposable service for each driver. The
// TestStored* fixtures separately check data written by 1.21.1 SDKs.
func TestNativeVectorStore(t *testing.T) {
	driver := os.Getenv("VDB_TEST_DRIVER")
	port, err := strconv.Atoi(os.Getenv("VDB_TEST_PORT"))
	if err != nil || port < 1024 || port > 65535 {
		t.Fatal("run dev/test-vector-store.sh with a disposable service")
	}
	const host = "127.0.0.1"
	url := "http://" + host + ":" + strconv.Itoa(port)
	key := os.Getenv("VDB_TEST_KEY")
	var store domain.MigrationIndex
	switch driver {
	case "chroma":
		store = adapter.Chroma{Host: host, Port: port}
	case "qdrant":
		store = adapter.Qdrant{Endpoint: domain.VectorEndpoint{URL: url}}
	case "weaviate":
		store = adapter.Weaviate{Endpoint: domain.VectorEndpoint{URL: url}}
	case "pgvector":
		v := &adapter.PGVector{VectorDatabase: adapter.VectorDatabase{Host: host, Port: port, User: "postgres", Password: key, Database: "postgres", Min: 1, Max: 3}}
		t.Cleanup(v.Close)
		store = v
	default:
		t.Fatal("unknown test driver", driver)
	}
	k := domain.Index{Backend: driver, Tenant: "local", Dataset: original, Collection: "TestCollection"}
	point := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: original, Document: original, Type: "text", Hash: "first"}, Content: "old format", Vector: []float64{1, 0}}
	if err := store.Upsert(t.Context(), k, []domain.Point{point}); err != nil {
		t.Fatalf("%s initial insert: %v", driver, err)
	}
	exerciseStore(t, store, k)
}
