package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (v *PGVector) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if nodes == nil {
		nodes = []string{}
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE meta->>'dataset_id'=$1 AND id=ANY($2::text[]::uuid[]) AND meta->>'doc_id'=id::text", k.Dataset, nodes).Scan(&n); err != nil {
			return err
		}
		if n != len(nodes) {
			return domain.ErrVectorStore
		}
		_, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE meta->>'dataset_id'=$1 AND NOT (id=ANY($2::text[]::uuid[]))", k.Dataset, nodes)
		return err
	})
	var pgErr *pgconn.PgError
	if len(nodes) == 0 && errors.As(err, &pgErr) && pgErr.Code == "42P01" {
		return nil
	}
	return vectorDBError(ctx, err)
}

func (v Qdrant) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	if k.Backend != "qdrant" {
		return domain.ErrVectorRoute
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return err
	}
	expected := make(map[string]string, len(nodes))
	for _, id := range nodes {
		expected[qdrantPointID(k.Dataset, id)] = id
	}
	matched := 0
	var remove []json.RawMessage
	request := fields{"filter": fields{"must": c.must()}, "limit": 256, "with_payload": []string{"group_id", "metadata.dataset_id", "metadata.doc_id"}, "with_vector": false}
	var offset json.RawMessage
	for {
		var reply struct {
			Points []struct {
				ID      json.RawMessage `json:"id"`
				Payload qPayload        `json:"payload"`
			} `json:"points"`
			Next json.RawMessage `json:"next_page_offset"`
		}
		err = c.call(ctx, "POST", "/points/scroll", request, &reply)
		if len(nodes) == 0 && offset == nil && errors.Is(err, errNoCollection) {
			return nil
		}
		if err != nil {
			return err
		}
		if reply.Points == nil {
			return domain.ErrVectorStore
		}
		for _, p := range reply.Points {
			if p.Payload.Dataset != k.Dataset || p.Payload.Metadata.Dataset != "" && p.Payload.Metadata.Dataset != k.Dataset || len(p.ID) == 0 {
				return domain.ErrVectorStore
			}
			var id string
			if p.ID[0] == '"' && json.Unmarshal(p.ID, &id) != nil {
				return domain.ErrVectorStore
			}
			if node, ok := expected[id]; ok {
				if node == "" || p.Payload.Metadata.Node != node {
					return domain.ErrVectorStore
				}
				expected[id] = ""
				matched++
			} else {
				remove = append(remove, p.ID)
			}
		}
		if len(reply.Next) == 0 || string(reply.Next) == "null" {
			break
		}
		if string(offset) == string(reply.Next) || len(reply.Points) == 0 {
			return domain.ErrVectorStore
		}
		offset = reply.Next
		request["offset"] = offset
	}
	if matched != len(nodes) {
		return domain.ErrVectorStore
	}
	for batch := range slices.Chunk(remove, 256) {
		if err := c.remove(ctx, fields{"has_id": batch}); err != nil {
			return err
		}
	}
	return nil
}

func (v Weaviate) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(ctx, k, false)
	if len(nodes) == 0 && errors.Is(err, errNoCollection) {
		return nil
	}
	if err != nil {
		return err
	}
	expected := make(map[string]string, len(nodes))
	for _, id := range nodes {
		expected[weaviatePointID(k.Collection, id)] = id
	}
	if len(expected) != len(nodes) {
		return domain.ErrVectorStore
	}
	var remove []string
	after := ""
	for {
		args := "limit:256"
		if after != "" {
			args += `,after:"` + after + `"`
		}
		rows, err := c.get(ctx, args, "")
		if err != nil {
			return err
		}
		for _, row := range rows {
			id := row.Extra.ID
			if uuid.Validate(id) != nil || id <= after {
				return domain.ErrVectorStore
			}
			after = id
			if row.Dataset != k.Dataset {
				continue
			}
			if node, ok := expected[id]; ok {
				if row.Node != node {
					return domain.ErrVectorStore
				}
				delete(expected, id)
			} else {
				remove = append(remove, id)
			}
		}
		if len(rows) < 256 {
			break
		}
	}
	if len(expected) > 0 {
		return domain.ErrVectorStore
	}
	return c.remove(ctx, remove)
}

// PGVector uses the source UUID directly and never deletes aliases on upsert.
func (v *PGVector) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

// vectorInventory validates a complete, dataset-scoped scan before allowing
// cleanup on stores whose physical key is the node ID.
type vectorInventory struct {
	remaining map[string]bool
	stale     []string
}

func newVectorInventory(nodes []string) (*vectorInventory, error) {
	v := &vectorInventory{remaining: make(map[string]bool, len(nodes))}
	for _, id := range nodes {
		if id == "" || v.remaining[id] {
			return nil, domain.ErrVectorStore
		}
		v.remaining[id] = true
	}
	return v, nil
}
func (v *vectorInventory) observe(id string) error {
	if id == "" {
		return domain.ErrVectorStore
	}
	if want, ok := v.remaining[id]; !ok {
		v.stale = append(v.stale, id)
	} else if !want {
		return domain.ErrVectorStore
	}
	v.remaining[id] = false
	return nil
}
func (v *vectorInventory) staleIDs() ([]string, error) {
	for _, missing := range v.remaining {
		if missing {
			return nil, domain.ErrVectorStore
		}
	}
	return v.stale, nil
}
