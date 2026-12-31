package adapter

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"maps"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestArchiveLegacyZip(t *testing.T) {
	_, b, data := publishFixture(t)
	root := data["workflow_runs"][0]
	r := archive.LegacyRun{ID: b.IDs()[0], Tenant: b.Tenant, Created: b.Runs[0].Created, App: root.String("app_id"), Flow: root.String("workflow_id")}
	files := ArchiveFiles{Bundles: blob.Local{Root: t.TempDir()}}
	for _, bad := range []string{"", "tenant", "workflow", "encoding", "version", "checksum", "count", "missing_count", "size", "unknown", "incomplete", "duplicate", "active", "truncated", "row"} {
		t.Run(bad, func(t *testing.T) {
			var buf bytes.Buffer
			z := zip.NewWriter(&buf)
			add := func(name string, body []byte) {
				f, err := z.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.Write(body); err != nil {
					t.Fatal(err)
				}
			}
			m := legacyManifest{Version: "1.0", Tenant: r.Tenant, Flow: r.Flow, Run: r.ID, App: r.App, Tables: map[string]legacyEntry{}}
			for _, table := range archive.TableNames() {
				var raw []byte
				if table == "workflow_runs" {
					row := maps.Clone(root)
					for _, k := range []string{"stop_requested_at", "task_id", "agent_calls_closed_at", "connection_context"} {
						delete(row, k)
					}
					row["created_at"] = archive.ISO(r.Created)
					switch bad {
					case "unknown":
						row["extra"] = 0
					case "incomplete":
						delete(row, "outputs")
					case "active":
						row["status"] = "running"
					case "row":
						row["app_id"] = r.ID
					}
					raw, _ = json.Marshal(row)
					if bad == "encoding" {
						raw = []byte("{")
					}
					raw = append(raw, 10)
				}
				size, count := int64(len(raw)), int64(len(data[table]))
				m.Tables[table] = legacyEntry{Rows: &count, Size: &size, Checksum: fmt.Sprintf("%x", md5.Sum(raw))}
				path := table + ".jsonl"
				if bad == "duplicate" && table == "workflow_trigger_logs" {
					path = "workflow_runs.jsonl"
				}
				add(path, raw)
			}
			info := m.Tables["workflow_app_logs"]
			switch bad {
			case "tenant":
				m.Tenant = r.ID
			case "workflow":
				m.Flow = r.App
			case "version":
				m.Version = "2.0"
			case "checksum":
				info.Checksum = m.Tables["workflow_runs"].Checksum
			case "count":
				*info.Rows = 1
			case "missing_count":
				info.Rows = nil
			case "size":
				*info.Size = 88
			}
			m.Tables["workflow_app_logs"] = info
			manifest, _ := json.Marshal(m)
			add("manifest.json", manifest)
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			if bad == "truncated" {
				buf.Truncate(buf.Len() - 48)
			}
			if err := files.Bundles.Replace(t.Context(), legacyHistoryKey(r), buf.Bytes()); err != nil {
				t.Fatal(err)
			}
			got, err := files.ReadLegacyHistory(t.Context(), r)
			if bad != "" {
				if err == nil {
					t.Fatal("invalid ZIP accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = data.CheckLive(got, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}
