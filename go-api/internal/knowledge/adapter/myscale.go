package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// MyScale uses the ClickHouse HTTP interface and the original MergeTree layout.
type MyScale struct {
	Host, User, Password, Database, FTSParams string
	Port                                      int
}
type myScaleTable struct {
	vectorHTTP
	name, own string
}

func (v MyScale) open(k domain.Index) (myScaleTable, error) {
	if k.Backend != "myscale" || k.Tenant == "" || !collectionName.MatchString(k.Dataset) || !milvusName.MatchString(v.Database) || !milvusName.MatchString(k.Collection) || v.Host == "" || strings.ContainsAny(v.Host, "/?#@%[]") || v.User == "" || v.Port <= 0 || v.Port > 65535 {
		return myScaleTable{}, domain.ErrVectorRoute
	}
	scheme := "http"
	if v.Port == 443 || v.Port == 8443 {
		scheme = "https"
	}
	h, err := newVectorHTTP(domain.VectorEndpoint{URL: scheme + "://" + net.JoinHostPort(v.Host, strconv.Itoa(v.Port))}, "", 60*time.Second)
	if err != nil {
		return myScaleTable{}, err
	}
	h.sign = func(r *http.Request, _ []byte) error { r.SetBasicAuth(v.User, v.Password); return nil }
	return myScaleTable{h, v.Database + "." + strings.ToLower(k.Collection), "JSONExtractString(toJSONString(metadata),'dataset_id')='" + k.Dataset + "'"}, nil
}

func (t myScaleTable) requestSQL(ctx context.Context, query []byte, params url.Values, out any) error {
	path := "/?allow_experimental_object_type=1&mutations_sync=2&wait_end_of_query=1"
	if len(params) > 0 {
		path += "&" + params.Encode()
	}
	if err := t.send(ctx, http.MethodPost, path, "text/plain", query, out); err != nil {
		return vectorDBError(ctx, err)
	}
	return nil
}

type myScaleRow struct {
	ID       string `json:"id"`
	Write    string `json:"revision"`
	Content  string `json:"text"`
	Metadata struct {
		domain.VectorMetadata
		Summary json.RawMessage `json:"is_summary"`
	} `json:"metadata"`
	Score *float64 `json:"dist"`
}

func (t myScaleTable) selectRows(ctx context.Context, sql string, params url.Values) ([]myScaleRow, error) {
	var out struct {
		Data []myScaleRow `json:"data"`
		Rows *int         `json:"rows"`
	}
	if err := t.requestSQL(ctx, []byte(sql+" FORMAT JSON"), params, &out); err != nil {
		return nil, err
	}
	if out.Rows == nil || out.Data == nil || *out.Rows != len(out.Data) {
		return nil, domain.ErrVectorStore
	}
	return out.Data, nil
}

func (t myScaleTable) exists(ctx context.Context) (bool, error) {
	rows, err := t.selectRows(ctx, "SELECT name AS id FROM system.tables WHERE concat(database,'.',name)='"+t.name+"' LIMIT 1", nil)
	return len(rows) > 0, err
}

func (t myScaleTable) ensure(ctx context.Context, v MyScale, dim int) error {
	if err := t.requestSQL(ctx, []byte("CREATE DATABASE IF NOT EXISTS "+v.Database), nil, nil); err != nil {
		return err
	}
	args := ""
	if v.FTSParams != "" {
		args = "('" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(v.FTSParams) + "')"
	}
	ddl := "CREATE TABLE IF NOT EXISTS " + t.name + `(
 id String, text String, vector Array(Float32), metadata JSON,
 CONSTRAINT cons_vec_len CHECK length(vector)=` + strconv.Itoa(dim) + `,
 VECTOR INDEX vidx vector TYPE DEFAULT('metric_type = Cosine'),
 INDEX text_idx text TYPE fts` + args + ") ENGINE = MergeTree ORDER BY id"
	return t.requestSQL(ctx, []byte(ddl), nil, nil)
}

func myScaleIDs(ids []string) (string, error) {
	if len(ids) == 0 {
		return "", domain.ErrVectorRoute
	}
	for _, id := range ids {
		if !collectionName.MatchString(id) {
			return "", domain.ErrVectorRoute
		}
	}
	return "('" + strings.Join(ids, "','") + "')", nil
}
func (t myScaleTable) remove(ctx context.Context, ids []string, extra string) error {
	for batch := range slices.Chunk(ids, 256) {
		list, err := myScaleIDs(batch)
		if err != nil {
			return err
		}
		stmt := "ALTER TABLE " + t.name + " DELETE WHERE " + t.own + " AND id IN " + list + extra
		if err = t.requestSQL(ctx, []byte(stmt), nil, nil); err != nil {
			return err
		}
	}
	return nil
}
func (v MyScale) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	t, err := v.open(k)
	if err != nil {
		return err
	}
	if ok, e := t.exists(ctx); e != nil || !ok {
		return e
	}
	return t.remove(ctx, ids, "")
}

const myScaleRevision = "JSONExtractString(toJSONString(metadata),'_dify_write')"

// MergeTree has no unique key. Record the old revisions before inserting.
// A failed insert leaves the prior rows in place. A concurrent writer's
// unobserved revision must never be included in our cleanup.
func (t myScaleTable) write(ctx context.Context, ids []string, points []domain.Point) error {
	list, err := myScaleIDs(ids)
	if err != nil {
		return err
	}
	rows, err := t.selectRows(ctx, "SELECT DISTINCT id,"+myScaleRevision+" AS revision FROM "+t.name+" WHERE "+t.own+" AND id IN "+list, nil)
	if err != nil {
		return err
	}
	prior := make(map[string][]string)
	for _, r := range rows {
		if !slices.Contains(ids, r.ID) || r.Write != "" && (len(r.Write) != 36 || uuid.Validate(r.Write) != nil) {
			return domain.ErrVectorStore
		}
		prior[r.Write] = append(prior[r.Write], r.ID)
	}
	var b bytes.Buffer
	b.WriteString("INSERT INTO " + t.name + " (id,text,vector,metadata) FORMAT JSONEachRow\n")
	enc := json.NewEncoder(&b)
	revision := uuid.NewString()
	for _, p := range points {
		m := struct {
			domain.VectorMetadata
			Write string `json:"_dify_write"`
		}{p.VectorMetadata, revision}
		if enc.Encode(fields{"id": p.Node, "text": p.Content, "vector": p.Vector, "metadata": m}) != nil {
			return domain.ErrEmbedding
		}
	}
	if err = t.requestSQL(ctx, b.Bytes(), nil, nil); err != nil {
		return err
	}
	for rev, old := range prior {
		if err = t.remove(ctx, old, " AND "+myScaleRevision+"='"+rev+"'"); err != nil {
			return err
		}
	}
	return nil
}
func (v MyScale) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	t, err := v.open(k)
	if err != nil {
		return err
	}
	if ok, e := t.exists(ctx); e != nil {
		return e
	} else if !ok {
		if err = t.ensure(ctx, v, len(points[0].Vector)); err != nil {
			return err
		}
	}
	for b := range slices.Chunk(points, 256) {
		if err = t.write(ctx, ids[:len(b)], b); err != nil {
			return err
		}
		ids = ids[len(b):]
	}
	return nil
}
func (v MyScale) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v MyScale) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	t, err := v.open(k)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		if ok, e := t.exists(ctx); e != nil || !ok {
			return e
		}
	}
	inventory, err := newVectorInventory(ids)
	if err != nil {
		return err
	}
	// Request one row beyond the cursor so a duplicate at a page
	// boundary cannot be skipped by the next strict lower bound.
	var last string
	for {
		rows, e := t.selectRows(ctx, "SELECT id,metadata FROM "+t.name+" WHERE "+t.own+" AND id>'"+last+"' ORDER BY id LIMIT 257", nil)
		if e != nil {
			return e
		}
		for i, r := range rows {
			if r.Metadata.Node != r.ID || r.Metadata.Dataset != k.Dataset || r.Metadata.Document == "" || !collectionName.MatchString(r.ID) || r.ID <= last {
				return domain.ErrVectorStore
			}
			if i == 256 {
				break
			}
			if err = inventory.observe(r.ID); err != nil {
				return err
			}
			last = r.ID
		}
		if len(rows) < 257 {
			break
		}
	}
	stale, err := inventory.staleIDs()
	if err != nil {
		return err
	}
	return t.remove(ctx, stale, "")
}

func (v MyScale) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 || len(q.Vector) == 0 && q.Text == "" {
		return nil, nil
	}
	t, err := v.open(k)
	if err != nil {
		return nil, err
	}
	filter := t.own
	if len(q.Documents) > 0 {
		list, e := myScaleIDs(q.Documents)
		if e != nil {
			return nil, e
		}
		filter += " AND JSONExtractString(toJSONString(metadata),'document_id') IN " + list
	}
	var params url.Values
	expr, order := "TextSearch('enable_nlq=false')(text, {query:String})", "DESC"
	if len(q.Vector) > 0 {
		data, e := json.Marshal(q.Vector)
		if e != nil {
			return nil, domain.ErrEmbedding
		}
		expr, order = "distance(vector, "+string(data)+")", "ASC"
		if q.Threshold > 0 {
			filter += " AND dist < " + strconv.FormatFloat(1-q.Threshold, 'g', -1, 64)
		}
	} else {
		params = url.Values{"param_query": {strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r").Replace(q.Text)}}
	}
	rows, err := t.selectRows(ctx, "SELECT id,text,metadata,"+expr+" AS dist FROM "+t.name+" WHERE "+filter+" ORDER BY dist "+order+" LIMIT "+strconv.Itoa(q.Limit), params)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Point, 0, len(rows))
	for _, r := range rows {
		m := r.Metadata.VectorMetadata
		if r.ID == "" || r.ID != m.Node || m.Document == "" || m.Dataset != k.Dataset || r.Score == nil || len(q.Documents) > 0 && !slices.Contains(q.Documents, m.Document) {
			return nil, domain.ErrVectorStore
		}
		m.Summary = string(r.Metadata.Summary) == "1" || string(r.Metadata.Summary) == "true"
		score := *r.Score
		if len(q.Vector) > 0 {
			score = 1 - score
			if q.Threshold > 0 && score <= q.Threshold {
				continue
			}
		}
		if !math.IsNaN(score) && !math.IsInf(score, 0) {
			out = append(out, domain.Point{VectorMetadata: m, Content: r.Content, Score: score})
		}
	}
	return out, nil
}
