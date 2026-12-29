package repo_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func TestSkillVersions(t *testing.T) {
	ctx := t.Context()
	s, sc, _ := packageStore(t)
	d, err := s.Import(ctx, sc, zipData(t, "export-team", "First", []byte{0, 1}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ExportVersion(ctx, sc, d.ID, ""); !errors.Is(err, domain.ErrUnpublished) {
		t.Fatal(err)
	}
	first, err := s.Publish(ctx, sc, d.ID, domain.VersionEdit{Name: "  First  ", Note: "Release 1"})
	if err != nil || first.Name != "First" || first.Number != 1 || first.PublisherName != nil || first.Publisher == nil || *first.Publisher != sc.Account || !first.Latest {
		t.Fatal(first, err)
	}
	name, data, err := s.ExportVersion(ctx, sc, d.ID, first.ID)
	if err != nil || name != "export-team-v1.zip" || int64(len(data)) != first.Size || first.Hash != domain.Digest([]byte(d.ID+":1:"+domain.Digest(data))) {
		t.Fatal(name, err)
	}
	var raw string
	var m domain.Manifest
	if err = s.Pool.QueryRow(ctx, "select manifest from skill_versions where id=$1", first.ID).Scan(&raw); err != nil || json.Unmarshal([]byte(raw), &m) != nil || len(m.Files) != 2 || m.Files[1].Hash != domain.Digest([]byte{0, 1}) || m.Display != "Export Team" {
		t.Fatal(raw, err)
	}
	other := domain.Scope{Tenant: uuid.NewString(), Account: sc.Account}
	if _, err = s.Version(ctx, other, d.ID, first.ID); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err = s.Overwrite(ctx, sc, d.ID, nil, zipData(t, d.Name, "Second", []byte{1, 0})); err != nil {
		t.Fatal(err)
	}
	second, err := s.Publish(ctx, sc, d.ID, domain.VersionEdit{})
	if err != nil || second.Number != 2 {
		t.Fatal(second, err)
	}
	v, err := s.Version(ctx, sc, d.ID, first.ID)
	if err != nil || v.Latest || len(v.Files) != 2 || v.Files[1].Tool != nil || !strings.Contains(*v.Files[0].Content, "description: First") {
		t.Fatal(v, err)
	}
	edited, err := s.EditVersion(ctx, sc, d.ID, first.ID, domain.VersionEdit{Note: "Renamed"})
	if err != nil || edited.PublisherName == nil || *edited.PublisherName != "Owner" || edited.Name != "" || edited.Note != "Renamed" || edited.Hash != first.Hash {
		t.Fatal(edited, err)
	}
	restored, err := s.Restore(ctx, sc, d.ID, first.ID)
	if err != nil || *restored.Published != second.ID || restored.Description != "First" || *restored.Files[2].Hash != domain.Digest([]byte{0, 1}) {
		t.Fatal(restored, err)
	}
	if _, err = s.DeleteVersion(ctx, sc, d.ID, uuid.NewString()); !errors.Is(err, domain.ErrVersion) {
		t.Fatal(err)
	}
	del, err := s.DeleteVersion(ctx, sc, d.ID, second.ID)
	if err != nil || !del.Deleted || *del.Latest != first.ID {
		t.Fatal(del, err)
	}
	name, current, err := s.ExportVersion(ctx, sc, d.ID, "")
	if err != nil || name != "export-team.zip" || !bytes.Equal(current, data) {
		t.Fatal(name, err)
	}
	del, err = s.DeleteVersion(ctx, sc, d.ID, first.ID)
	if err != nil || del.Latest != nil {
		t.Fatal(del, err)
	}
	if _, err = s.Restore(ctx, sc, d.ID, first.ID); !errors.Is(err, domain.ErrVersion) {
		t.Fatal(err)
	}
	if rows, err := s.Versions(ctx, sc, d.ID); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestSkillConcurrentPublishes(t *testing.T) {
	ctx := t.Context()
	s, sc, _ := packageStore(t)
	name := "releases"
	d, err := s.Create(ctx, sc, domain.Create{Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	const runs = 6
	ch := make(chan error, runs)
	for i := range runs {
		go func() {
			_, err := s.Publish(ctx, sc, d.ID, domain.VersionEdit{Note: fmt.Sprint(i)})
			ch <- err
		}()
	}
	for range runs {
		if err := <-ch; err != nil {
			t.Error(err)
		}
	}
	rows, err := s.Versions(ctx, sc, d.ID)
	if err != nil || len(rows) != runs {
		t.Fatal(rows, err)
	}
	hashes := map[string]bool{}
	for i, row := range rows {
		if int(row.Number) != runs-i || row.Latest != (i == 0) || hashes[row.Hash] {
			t.Fatal(rows)
		}
		hashes[row.Hash] = true
	}
	del, err := s.DeleteVersion(ctx, sc, d.ID, rows[3].ID)
	if err != nil || *del.Latest != rows[0].ID {
		t.Fatal(del, err)
	}
}
