package adapter

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func spaceSQLTest(t *testing.T) (*spaceTiDB, sqlmock.Sqlmock) {
	t.Helper()
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c := &spaceTiDB{db, conn}
	t.Cleanup(func() {
		m.ExpectClose()
		if err := c.Close(); err != nil {
			t.Error(err)
		}
		if err := m.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return c, m
}

func existingSpaceTable(m sqlmock.Sqlmock, name string, available int) {
	m.ExpectQuery("TABLE_NAME FROM information_schema.TABLES").WithArgs("ai", name).WillReturnRows(sqlmock.NewRows([]string{"TABLE_NAME"}).AddRow(name))
	m.ExpectExec("USE `ai`").WillReturnResult(sqlmock.NewResult(0, 0))
	if available >= 0 {
		m.ExpectQuery("AVAILABLE FROM information_schema.TIFLASH_REPLICA").WithArgs("ai", name).WillReturnRows(sqlmock.NewRows([]string{"AVAILABLE"}).AddRow(available))
	}
}

func TestSpaceTiDBSearch(t *testing.T) {
	c, m := spaceSQLTest(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	r := domain.SpaceRequest{Scope: domain.SpaceIndex{IndexVersion: "legacy"}, Operation: "search", IDs: []string{"a", "b"}, Query: "x y!%_ x", Limit: 3}
	for _, version := range []string{"legacy", "database-fts@2"} {
		r.Scope.IndexVersion = version
		name := r.Scope.Collections(false)[0]
		existingSpaceTable(m, name, 1)
		search := m.ExpectQuery(`READ_FROM_STORAGE\(TIFLASH\[` + name + `\]\) MAX_EXECUTION_TIME\([0-9]+\).*fts_match_word.*IGNORE INDEX \(PRIMARY\).*ORDER BY score DESC, id LIMIT`)
		if r.Scope.Raw() {
			search.WithArgs(r.Query, r.Query, "a", "b", 3)
		} else {
			search.WithArgs(r.Query, r.Query, "a", "b", "% x %", "% y!!!%!_ %", 3)
		}
		search.WillReturnRows(sqlmock.NewRows([]string{"id", "score"}).AddRow("b", .2))
		hits, err := c.Execute(ctx, name, r)
		if err != nil || len(hits.Matches) != 1 || hits.Matches[0].ID != "b" || *hits.Matches[0].Score != .2 {
			t.Fatal(hits, err)
		}
	}
	name := r.Scope.Collections(false)[0]
	existingSpaceTable(m, name, 0)
	if _, err := c.Execute(ctx, name, r); err != domain.ErrVectorPending {
		t.Fatal("unavailable replica", err)
	}
	if _, err := c.Execute(ctx, name+"foo", r); err != domain.ErrVectorRoute {
		t.Fatal("foreign table", err)
	}
}

func TestSpaceTiDBWrite(t *testing.T) {
	c, m := spaceSQLTest(t)
	r := domain.SpaceRequest{Scope: domain.SpaceIndex{IndexVersion: "database-fts@2"}, Operation: "upsert", Points: []domain.SpacePoint{{ID: "p", Text: "body", Generation: "g", Hash: "h"}}}
	name := r.Scope.Collections(true)[0]
	m.ExpectExec("CREATE DATABASE IF NOT EXISTS").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectQuery("TABLE_NAME FROM information_schema.TABLES").WithArgs("ai", name).WillReturnRows(sqlmock.NewRows([]string{"TABLE_NAME"}))
	m.ExpectExec("USE `ai`").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectExec("CREATE TABLE IF NOT EXISTS").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectQuery("SHOW INDEX FROM").WillReturnRows(sqlmock.NewRows([]string{"Index"}))
	m.ExpectExec("ALTER TABLE .*WITH PARSER MULTILINGUAL ADD_COLUMNAR_REPLICA_ON_DEMAND").WillReturnError(&mysql.MySQLError{Number: 1061})
	m.ExpectQuery("AVAILABLE FROM information_schema.TIFLASH_REPLICA").WithArgs("ai", name).WillReturnRows(sqlmock.NewRows([]string{"AVAILABLE"}).AddRow(1))
	m.ExpectExec("INSERT INTO .*ON DUPLICATE KEY UPDATE id=id").WithArgs("p", "g", "h", "body").WillReturnResult(sqlmock.NewResult(0, 1))
	ctx := t.Context()
	if _, err := c.Execute(ctx, name, r); err != nil {
		t.Fatal(err)
	}
	r.Points = nil
	r.IDs = []string{"p"}
	for _, op := range []string{"get", "delete"} {
		r.Operation = op
		existingSpaceTable(m, name, -1)
		if op == "delete" {
			m.ExpectExec("DELETE FROM").WithArgs("p").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		m.ExpectQuery("SELECT id,generation_id,content_hash,text FROM").WithArgs("p").WillReturnRows(sqlmock.NewRows([]string{"id", "generation_id", "content_hash", "text"}).AddRow("p", "g", "h", "body"))
		result, err := c.Execute(ctx, name, r)
		if op == "get" && (err != nil || len(result.Points) != 1 || result.Points[0].Text != "body") {
			t.Fatal(err)
		}
		if op == "delete" && err != domain.ErrVectorStore {
			t.Fatal("unconfirmed delete", err)
		}
	}
}
