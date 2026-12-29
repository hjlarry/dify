package repo_test

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
	"github.com/langgenius/dify/go-api/internal/skill/repo"
)

func setup(t *testing.T) (*repo.Store, domain.Scope) {
	t.Helper()
	db := pgtest.Open(t)
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Workspace')", sc.Tenant)
	pgtest.Exec(t, db, "INSERT INTO accounts(id,email,name,status) VALUES($1,'owner@example.org','Owner','active')", sc.Account)
	return &repo.Store{Pool: db}, sc
}

func TestWorkspaceSkills(t *testing.T) {
	s, sc := setup(t)
	ctx := t.Context()
	a, display := "example", "100% test"
	in := domain.Create{Name: &a, Display: &display, Tags: []string{"Demo", "ops", "OPS"}}
	d, err := s.Create(ctx, sc, in)
	if err != nil || d.CreatorName == nil || *d.CreatorName != "Owner" || len(d.Files) != 1 || d.Files[0].ID == nil || len(d.Tags) != 2 {
		t.Fatal(d, err)
	}
	if _, err = s.Create(ctx, sc, in); !errors.Is(err, domain.ErrTaken) {
		t.Fatal("duplicate", err)
	}
	_, err = s.Create(ctx, sc, domain.Create{Tags: []string{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		keyword string
		tags    []string
		total   int
	}{
		{"", nil, 2}, {"%", nil, 1}, {"", []string{"DEMO", "ops"}, 1}, {"", []string{"ops", "private"}, 0}, {"", []string{"Demo"}, 2}, {"EXAMPLE", nil, 1},
	} {
		page, err := s.List(ctx, sc, domain.Query{Keyword: tc.keyword, Tags: tc.tags, Page: 1, Limit: 1})
		if err != nil || page.Total != tc.total || page.More != (tc.total > 1) || len(page.Data) != min(tc.total, 1) {
			t.Fatal(tc, page, err)
		}
	}
	tags, err := s.Tags(ctx, sc)
	if err != nil || len(tags) != 2 || tags[0].Count != 2 || tags[0].Name != "Demo" {
		t.Fatal(tags, err)
	}
	display = "改名"
	old := d.Updated - 1
	if _, err = s.Edit(ctx, sc, d.ID, domain.Metadata{Display: &display, Expected: &old, Tags: []string{}}); err == nil {
		t.Fatal("stale update")
	}
	updated, err := s.Edit(ctx, sc, d.ID, domain.Metadata{Display: &display, Expected: &d.Updated, Tags: []string{}})
	if err != nil || len(updated.Tags) != 0 || updated.Name != a || updated.Display != display {
		t.Fatal(updated, err)
	}
	read, err := s.Draft(ctx, sc, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	file := read.Files[0]
	if *file.ID != *d.Files[0].ID || !strings.Contains(*file.Content, display) || *file.Hash != domain.Digest([]byte(*file.Content)) || *file.Size != int64(len(*file.Content)) {
		t.Fatal(file)
	}
	sc.Tenant = uuid.NewString()
	if _, err = s.Draft(ctx, sc, d.ID); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err = s.Edit(ctx, sc, d.ID, domain.Metadata{}); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}

func TestSkillCapacity(t *testing.T) {
	s, sc := setup(t)
	pgtest.Exec(t, s.Pool, `INSERT INTO skills(id,tenant_id,name,display_name,icon,description,name_manually_edited,visibility)
 SELECT gen_random_uuid(),$1,'s-'||n,'s','','',false,'workspace' FROM generate_series(1,499) n`, sc.Tenant)
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for range 3 {
		wg.Go(func() {
			if _, err := s.Create(t.Context(), sc, domain.Create{}); err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, domain.ErrLimit) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatal(accepted.Load())
	}
}
