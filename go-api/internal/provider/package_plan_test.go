package provider_test

import (
	"bytes"
	"context"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type packageDownloads struct {
	usecase.PackageSource
	calls atomic.Int32
}

func (p *packageDownloads) Download(context.Context, string, *domain.Release, int) ([]byte, error) {
	p.calls.Add(1)
	return []byte("release"), nil
}

// spec: plugin-management/cloud-billing-outage-fails-closed-for-local-packages
// spec: plugin-management/cloud-paid-workspace-can-upload-and-install-local-packages
// spec: plugin-management/cloud-sandbox-cannot-upload-or-install-local-packages
// spec: plugin-management/community-and-enterprise-skip-billing-for-local-packages
func TestLocalPackagePlan(t *testing.T) {
	const path = ws + "plugin/"
	const old = "langgenius/demo:1.0.0@0123456789abcdef0123456789abcdef"
	const id = "langgenius/demo:1.1.0@0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		edition, plan string
		status        int
	}{
		{"COMMUNITY", "error", 200}, {"ENTERPRISE", "error", 200},
		{"CLOUD", "error", 503}, {"CLOUD", "sandbox", 403},
		{"CLOUD", "professional", 200}, {"CLOUD", "team", 200},
	} {
		t.Run(tc.edition+"/"+tc.plan, func(t *testing.T) {
			daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
				switch c.Path {
				case "management/install/upload/package", "management/decode/from_identifier":
					mock.Reply(w, obj{"unique_identifier": id, "manifest": obj{"name": "demo"}})
				case "management/install/upload/bundle":
					mock.Reply(w, []obj{{"type": "package"}})
				case "management/install/identifiers", "management/install/upgrade":
					mock.Reply(w, obj{"all_installed": true, "task_id": ""})
				case "debugging/key":
					mock.Reply(w, obj{"key": "local"})
				default:
					t.Error(c.Path)
					http.NotFound(w, r)
				}
			})
			packages := &packageDownloads{}
			c := serveConfigured(t, daemon, func(s *usecase.Service) { s.Packages = packages })
			c.Login()
			c.Auth.Config.Edition = tc.edition
			c.SignIn()
			billing := &pluginPlan{SaaSPort: c.Auth.SaaS}
			billing.plan.Store(tc.plan)
			c.Auth.SaaS = billing
			before := len(daemon.Calls())
			for _, field := range []string{"pkg", "bundle"} {
				var buf bytes.Buffer
				w := multipart.NewWriter(&buf)
				part, err := w.CreateFormFile(field, "demo.dify"+field)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = io.WriteString(part, "local"); err != nil {
					t.Fatal(err)
				}
				if err = w.Close(); err != nil {
					t.Fatal(err)
				}
				c.Do("POST", "/console/api/"+path+"upload/"+field, w.FormDataContentType(), &buf, tc.status)
			}
			c.JSON("POST", path+"install/pkg", obj{"plugin_unique_identifiers": []string{id}}, tc.status)
			release := obj{"repo": "demo/official", "version": "v1", "package": "demo.difypkg"}
			c.JSON("POST", path+"upload/github", release, tc.status)
			release["plugin_unique_identifier"] = id
			c.JSON("POST", path+"install/github", release, tc.status)
			release["original_plugin_unique_identifier"], release["new_plugin_unique_identifier"] = old, id
			c.JSON("POST", path+"upgrade/github", release, tc.status)
			c.JSON("GET", path+"debugging-key", nil, tc.status)
			var wantBilling int32
			if tc.edition == "CLOUD" {
				wantBilling = 7
			}
			if billing.calls.Load() != wantBilling {
				t.Fatal("billing calls", billing.calls.Load())
			}
			sent := map[string]int{}
			for _, call := range daemon.Calls()[before:] {
				sent[call.Path]++
			}
			if tc.status != 200 {
				if len(sent) != 0 || packages.calls.Load() != 0 {
					t.Fatal("rejected package triggered I/O", sent, packages.calls.Load())
				}
				return
			}
			want := map[string]int{
				"management/install/upload/package": 2, "management/install/upload/bundle": 1,
				"management/decode/from_identifier": 3, "management/install/identifiers": 2,
				"management/install/upgrade": 1, "debugging/key": 1,
			}
			if !maps.Equal(sent, want) || packages.calls.Load() != 1 {
				t.Fatal("package I/O", sent, packages.calls.Load())
			}
		})
	}
}
