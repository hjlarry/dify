package domain

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

const SpaceWindow = 2048
const SpaceIndexBytes = 32 << 20

var ErrSpaceIndex = errors.New("invalid KnowledgeFS index operation")

type SpaceIndex struct {
	Tenant, Space     string
	IndexVersion      string
	VectorSpace, Kind string
	Dimension         int
}

func (s SpaceIndex) Text() bool { return s.IndexVersion != "" }
func (s SpaceIndex) Raw() bool  { return s.IndexVersion == "database-fts@2" }

// Collections are named by the complete normalized scope. Updates go to
// the typed name only. Reads and deletes must also include older vectors.
func (s SpaceIndex) Collections(write bool) []string {
	scope := Object{"tenant_id": s.Tenant, "knowledge_space_id": s.Space}
	if s.Text() {
		scope["index_version"] = s.IndexVersion
	} else {
		scope["vector_space_id"], scope["kind"], scope["dimension"] = s.VectorSpace, s.Kind, s.Dimension
	}
	data, _ := pyjson.CompactASCII(scope)
	hash := sha256.Sum256([]byte(data))
	id := hex.EncodeToString(hash[:])
	if s.Text() {
		return []string{"knowledgefs_v1_fts_" + id[:32]}
	}
	prefix := "knowledgefs_v1_" + strings.ReplaceAll(s.Kind, "-", "_") + "_"
	names := []string{prefix + id[:min(32, 56-len(prefix))]}
	if !write {
		names = append(names, "knowledgefs_v1_"+id[:40])
	}
	return names
}

type SpacePoint struct {
	ID         string    `json:"id"`
	Generation string    `json:"generation_id"`
	Hash       string    `json:"content_hash"`
	Vector     []float64 `json:"vector,omitempty"`
	Text       string    `json:"text,omitempty"`
}

type SpaceRequest struct {
	Operation string
	Scope     SpaceIndex
	Points    []SpacePoint
	IDs       []string
	Query     string
	Vector    []float64
	Limit     int
}

func (r SpaceRequest) BatchID() string {
	ids := make([]string, len(r.Points))
	for i, p := range r.Points {
		ids[i] = p.ID
	}
	slices.Sort(ids)
	// json.dumps(sorted(ids)) uses a separator with a space.
	hash := sha256.Sum256([]byte(`["` + strings.Join(ids, `", "`) + `"]`))
	return hex.EncodeToString(hash[:])
}

func spaceID(value any) string {
	s, _ := value.(string)
	if len(s) != 36 {
		return ""
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return ""
	}
	return id.String()
}

func spaceIDs(v any, search bool) ([]string, bool) {
	var ids []string
	switch raw := v.(type) {
	case string:
		if !search || len(raw) > base64.StdEncoding.EncodedLen(4*SpaceWindow*16) {
			return nil, false
		}
		data, err := base64.StdEncoding.Strict().DecodeString(raw)
		if err != nil || len(data)%16 != 0 || len(data) <= 16*SpaceWindow || len(data) > 16*4*SpaceWindow || base64.StdEncoding.EncodeToString(data) != raw {
			return nil, false
		}
		for i := 0; i < len(data); i += 16 {
			ids = append(ids, uuid.UUID(data[i:i+16]).String())
		}
	case []any:
		if len(raw) > SpaceWindow {
			return nil, false
		}
		for _, v := range raw {
			ids = append(ids, spaceID(v))
		}
	default:
		return nil, false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return nil, false
		}
		seen[id] = true
	}
	return ids, true
}

func spaceVector(value any) ([]float64, bool) {
	a, ok := value.([]any)
	if !ok || len(a) > 16384 {
		return nil, false
	}
	result := make([]float64, len(a))
	for i, v := range a {
		var n float64
		var err error
		switch x := v.(type) {
		case json.Number:
			n, err = x.Float64()
		case string:
			if strings.ContainsAny(x, "xX") {
				return nil, false
			}
			n, err = strconv.ParseFloat(strings.TrimSpace(x), 64)
		case bool:
			if x {
				n = 1
			}
		default:
			return nil, false
		}
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, false
		}
		result[i] = n
	}
	return result, true
}

func (s SpaceIndex) ValidVector(v []float64) bool {
	if s.Text() || len(v) != s.Dimension {
		return false
	}
	nonzero := false
	for _, x := range v {
		if math.IsNaN(x) || math.Abs(x) > 1e10 {
			return false
		}
		if x != 0 {
			nonzero = true
		}
	}
	return nonzero
}

func (p SpacePoint) Valid(scope SpaceIndex) bool {
	if p.ID == "" || spaceID(p.ID) != p.ID || p.Generation == "" || spaceID(p.Generation) != p.Generation || !lowerHex(p.Hash, 64) {
		return false
	}
	if scope.Text() {
		if len(p.Vector) != 0 || len(p.Text) > 1<<20 || strings.TrimSpace(p.Text) == "" || !utf8.ValidString(p.Text) {
			return false
		}
		digest := sha256.Sum256([]byte(p.Text))
		return hex.EncodeToString(digest[:]) == p.Hash
	}
	return p.Text == "" && scope.ValidVector(p.Vector)
}

func parseSpaceScope(v any, text bool) (SpaceIndex, bool) {
	raw, _ := v.(Object)
	s := SpaceIndex{Tenant: spaceID(raw["tenant_id"]), Space: spaceID(raw["knowledge_space_id"])}
	if s.Tenant == "" || s.Space == "" {
		return s, false
	}
	if text {
		s.IndexVersion, _ = raw["index_version"].(string)
		return s, len(raw) == 3 && s.IndexVersion != "" && utf8.RuneCountInString(s.IndexVersion) <= 256
	}
	s.VectorSpace, _ = raw["vector_space_id"].(string)
	s.Kind, _ = raw["kind"].(string)
	s.Dimension, _ = knowledgeInt(raw["dimension"])
	switch s.Kind {
	case "dense", "visual", "graph-entity", "graph-relation":
	default:
		return s, false
	}
	return s, len(raw) == 5 && s.VectorSpace != "" && utf8.RuneCountInString(s.VectorSpace) <= 256 && s.Dimension > 0 && s.Dimension <= 16384
}

func (s SpaceIndex) parsePoints(value any) ([]SpacePoint, bool) {
	items, ok := value.([]any)
	if !ok || len(items) > 64 {
		return nil, false
	}
	seen := make(map[string]bool, len(items))
	points := make([]SpacePoint, 0, len(items))
	for _, item := range items {
		fields, _ := item.(Object)
		if len(fields) != 4 {
			return nil, false
		}
		p := SpacePoint{ID: spaceID(fields["id"]), Generation: spaceID(fields["generation_id"])}
		p.Hash, _ = fields["content_hash"].(string)
		if s.Text() {
			p.Text, _ = fields["text"].(string)
		} else {
			p.Vector, _ = spaceVector(fields["vector"])
		}
		if seen[p.ID] || !p.Valid(s) {
			return nil, false
		}
		seen[p.ID] = true
		points = append(points, p)
	}
	return points, true
}

// ParseSpaceRequest keeps the text and vector schemas disjoint. Every
// operation is either a bounded write or has a nonempty authorized ID set.
func ParseSpaceRequest(data []byte, text bool) (SpaceRequest, error) {
	var bad SpaceRequest
	if len(data) > SpaceIndexBytes {
		return bad, ErrSpaceIndex
	}
	raw, ok := spaceJSON(data)
	if !ok {
		return bad, ErrSpaceIndex
	}
	r := SpaceRequest{Limit: 10}
	r.Scope, ok = parseSpaceScope(raw["scope"], text)
	if !ok {
		return bad, ErrSpaceIndex
	}
	r.Operation, _ = raw["operation"].(string)
	search := r.Operation == "search"
	for key, v := range raw {
		switch key {
		case "operation", "scope":
		case "text_format":
			ok = r.Scope.Raw() && v == "raw"
		case "points":
			r.Points, ok = r.Scope.parsePoints(v)
		case "ids":
			r.IDs, ok = spaceIDs(v, search)
		case "query":
			r.Query, ok = v.(string)
			ok = ok && text
		case "query_vector":
			r.Vector, ok = spaceVector(v)
			ok = ok && !text
		case "limit":
			r.Limit, _ = knowledgeInt(v)
			ok = r.Limit >= 1 && r.Limit <= 256
		default:
			ok = false
		}
		if !ok {
			return bad, ErrSpaceIndex
		}
	}
	if r.Scope.Raw() && raw["text_format"] != "raw" {
		return bad, ErrSpaceIndex
	}
	if r.Operation == "upsert" {
		if len(r.Points) == 0 || len(r.IDs) != 0 || r.Query != "" || len(r.Vector) != 0 {
			return bad, ErrSpaceIndex
		}
		return r, nil
	}
	if len(r.IDs) == 0 || len(r.Points) != 0 {
		return bad, ErrSpaceIndex
	}
	switch r.Operation {
	case "get", "delete":
		if r.Query != "" || len(r.Vector) > 0 || r.Operation == "get" && len(r.IDs) > 64 {
			return bad, ErrSpaceIndex
		}
	case "search":
		if text {
			n := utf8.RuneCountInString(r.Query)
			if n > 32000 || r.Scope.Raw() && n > 16000 || strings.TrimSpace(r.Query) == "" {
				return bad, ErrSpaceIndex
			}
		} else if !r.Scope.ValidVector(r.Vector) {
			return bad, ErrSpaceIndex
		}
	default:
		return bad, ErrSpaceIndex
	}
	return r, nil
}

type SpaceMatch struct {
	ID    string   `json:"id"`
	Score *float64 `json:"score,omitempty"`
}

type SpaceIndexResult struct {
	Points  []SpacePoint   `json:"points"`
	Matches []SpaceMatch   `json:"matches"`
	Batches [][]SpaceMatch `json:"match_batches,omitempty"`
}

// Execute targets one collection and one authorization window. A missing
// collection is (nil, nil). Any provider failure invalidates all windows.
type SpaceIndexClient interface {
	Execute(context.Context, string, SpaceRequest) (*SpaceIndexResult, error)
	Close() error
}

type OpenSpaceIndex func(context.Context, SpaceIndex, bool) (SpaceIndexClient, error)

func TopSpaceMatches(hits []SpaceMatch, limit int) []SpaceMatch {
	slices.SortFunc(hits, func(a, b SpaceMatch) int {
		if diff := cmp.Compare(*b.Score, *a.Score); diff != 0 {
			return diff
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return hits[:min(limit, len(hits))]
}
