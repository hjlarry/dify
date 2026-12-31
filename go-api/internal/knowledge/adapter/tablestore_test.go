package adapter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	ots "github.com/aliyun/aliyun-tablestore-go-sdk/tablestore"
	"github.com/aliyun/aliyun-tablestore-go-sdk/tablestore/otsprotocol"
	"github.com/golang/protobuf/proto"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestTableStoreLegacyTags(t *testing.T) {
	m := domain.VectorMetadata{Node: "point", Dataset: "dataset", Document: "doc", Hash: "hash", Summary: true, Original: "original", Type: "text"}
	if got := otsTags(m); !slices.Equal(got, []string{"doc_id=point", "doc_hash=hash", "dataset_id=dataset", "document_id=doc", "doc_type=text", "is_summary=True", "original_chunk_id=original"}) {
		t.Fatal(got)
	}
	raw := `{"doc_id":"point","document_id":"doc","dataset_id":"dataset"}`
	row := []*ots.AttributeColumn{{ColumnName: "metadata", Value: raw}}
	if _, _, err := otsMetadata(otsKey("foreign"), row); err == nil {
		t.Fatal("mismatched id")
	}
	if meta, s, err := otsMetadata(otsKey("point"), row); err != nil || s != raw || meta.Dataset != "dataset" {
		t.Fatal(meta, s, err)
	}
	cond := otsCondition(raw)
	eq := cond.ColumnCondition.(*ots.SingleColumnCondition)
	if !eq.FilterIfMissing || !eq.LatestVersionOnly || eq.ColumnValue != raw || cond.RowExistenceExpectation != ots.RowExistenceExpectation_EXPECT_EXIST || otsCondition("").RowExistenceExpectation != ots.RowExistenceExpectation_EXPECT_NOT_EXIST {
		t.Fatal(cond)
	}
}

func TestTableStorePartialSearch(t *testing.T) {
	ctx := t.Context()
	k := domain.Index{Dataset: "dataset", Collection: "Legacy"}
	q := domain.VectorQuery{Text: "word", Limit: 1}
	v := TableStore{Instance: "test", KeyID: "test", Secret: "test"}
	for _, endpoint := range []string{"http://provider.invalid", "https://username@provider.invalid", "https://provider.invalid/path"} {
		v.Endpoint = endpoint
		if _, err := v.Search(ctx, k, q); !errors.Is(err, domain.ErrVectorRoute) {
			t.Fatal(endpoint, err)
		}
	}
	// The SDK calls log.Fatal if it sees this response.
	raw, err := proto.Marshal(&otsprotocol.SearchResponse{TotalHits: proto.Int64(1), IsAllSucceeded: proto.Bool(true), SearchHits: []*otsprotocol.SearchHit{{Score: proto.Float64(1)}}})
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Search" || r.Header.Get("x-ots-signature") == "" {
			t.Error("missing signature or wrong path")
		}
		w.Write(raw)
	}))
	defer s.Close()
	v.Endpoint = s.URL
	if _, err = v.Search(ctx, k, q); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = v.Search(canceled, k, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
