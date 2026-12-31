package adapter

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	pb "github.com/tencent/vectordatabase-sdk-go/tcvectordb/olama"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestTencentMetadata(t *testing.T) {
	for _, old := range []bool{false, true} {
		c := tencentIndex{legacy: old}
		p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: "d", Node: "n", Document: "doc", Summary: true, Original: "orig"}, Vector: []float64{1, 0}, Content: "summary"}
		doc := c.document(p, nil)
		doc.Score = .25
		f := doc.Fields["metadata"]
		raw := f.GetValJson()
		want := .25
		if old {
			raw = f.GetValStr()
			want = .75
		}
		if !strings.Contains(string(raw), `"is_summary":1`) {
			t.Fatal(string(raw))
		}
		got, err := tcPoint(doc)
		if err != nil || got.VectorMetadata != p.VectorMetadata || got.Score != want || got.Content != p.Content {
			t.Fatal(got, err)
		}
		doc.Id = "foreign"
		if _, err = tcPoint(doc); err == nil {
			t.Fatal("ignored primary key")
		}
	}
}

func TestTencentPartialWriteAndScan(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		md, _ := metadata.FromIncomingContext(stream.Context())
		if !slices.Equal(md.Get("authorization"), []string{"Bearer account=test&api_key=local"}) {
			t.Error("authorization")
		}
		path, _ := grpc.MethodFromServerStream(stream)
		switch path {
		case "/database/list":
			if err := stream.RecvMsg(&pb.DatabaseRequest{}); err != nil {
				return err
			}
			return stream.SendMsg(&pb.DatabaseResponse{Databases: []string{"db"}})
		case "/collection/describe":
			r := &pb.DescribeCollectionRequest{}
			if err := stream.RecvMsg(r); err != nil {
				return err
			}
			if r.Collection != "existing" || r.Database != "db" {
				t.Error("wrong collection")
			}
			return stream.SendMsg(&pb.DescribeCollectionResponse{Collection: &pb.CreateCollectionRequest{Database: r.Database, Collection: r.Collection, Indexes: map[string]*pb.IndexColumn{"vector": {Dimension: 2}, "metadata": {FieldType: "json"}}}})
		case "/document/query":
			r := &pb.QueryRequest{}
			if err := stream.RecvMsg(r); err != nil {
				return err
			}
			if r.ReadConsistency != "strongConsistency" {
				t.Error("eventual inventory read")
			}
			return stream.SendMsg(&pb.QueryResponse{})
		case "/document/upsert":
			r := &pb.UpsertRequest{}
			if err := stream.RecvMsg(r); err != nil {
				return err
			}
			if len(r.Documents) != 2 {
				t.Error("wrong batch length")
			}
			return stream.SendMsg(&pb.UpsertResponse{AffectedCount: 1})
		case "/document/count":
			if err := stream.RecvMsg(&pb.CountRequest{}); err != nil {
				return err
			}
			return stream.SendMsg(&pb.CountResponse{Count: 2})
		default:
			t.Error("unexpected RPC", path)
			return domain.ErrVectorStore
		}
	}))
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()
	v := Tencent{Endpoint: "http://" + ln.Addr().String(), Username: "test", Key: "local", Database: "db", Timeout: 5 * time.Second}
	k := domain.Index{Dataset: "d", Collection: "Existing"}
	point := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: "d", Node: "n", Document: "doc"}, Content: "text", Vector: []float64{0, 1}}
	other := point
	other.Node = "other"
	if err = v.Upsert(t.Context(), k, []domain.Point{point, other}); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal("partial write", err)
	}
	if err = v.VerifyAndPrune(t.Context(), k, nil); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal("truncated scan", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = v.Delete(ctx, k, []string{"n"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
