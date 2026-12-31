package domain

import (
	"context"
	"errors"
	"math"
)

var ErrVectorStore = errors.New("vector store request failed")

type VectorMetadata struct {
	Node     string `json:"doc_id"`
	Hash     string `json:"doc_hash"`
	Dataset  string `json:"dataset_id"`
	Document string `json:"document_id"`
	Type     string `json:"doc_type,omitempty"`
	Summary  bool   `json:"is_summary,omitempty"`
	Original string `json:"original_chunk_id,omitempty"`
}

type Point struct {
	VectorMetadata
	Content string
	Vector  []float64
	Score   float64
}

type VectorQuery struct {
	Text      string
	Vector    []float64
	Documents []string
	Limit     int
	Threshold float64
}

type VectorStore interface {
	Upsert(context.Context, Index, []Point) error
	Delete(context.Context, Index, []string) error
	Search(context.Context, Index, VectorQuery) ([]Point, error)
}

type VectorEndpoint struct {
	URL string
	Key string `json:"-"`
}

var ErrVectorPending = errors.New("workspace vector backend is being provisioned")

// TiDBBinding is only used internally. The KnowledgeFS response is sealed
// for the requesting tenant before it is written to the wire.
type TiDBBinding struct {
	ClusterID, Endpoint, Account, Password string `json:"-"`
}

type TiDBClusters interface {
	Create(ctx context.Context, name, password string) (string, error)
	Ready(ctx context.Context, id string) (account, endpoint string, err error)
}

func Cosine(query, document []float64) float64 {
	if len(query) != len(document) {
		return 0
	}
	var dot, x, y float64
	for i, v := range query {
		w := document[i]
		dot += v * w
		x += v * v
		y += w * w
	}
	if x == 0 || y == 0 {
		return 0
	}
	return dot / (math.Sqrt(x) * math.Sqrt(y))
}

// MigrationIndex verifies a complete set of new point IDs before pruning
// obsolete rows in the same dataset. A regular segment edit must never prune.
type MigrationIndex interface {
	VectorStore
	StageMigrationPoints(context.Context, Index, []Point) error
	VerifyAndPrune(context.Context, Index, []string) error
}

// VectorMigration identifies the source row and the intended destination.
// Revision changes on every write to the source dataset.
type VectorMigration struct {
	Target                    Index
	Actor, Previous, Revision string
	Busy                      bool
}
