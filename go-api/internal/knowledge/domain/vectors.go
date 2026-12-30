package domain

import (
	"context"
	"errors"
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
