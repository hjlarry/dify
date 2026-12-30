package transport_test

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func toolDraft(id, marker string) string {
	return fmt.Sprintf(`{"graph":{"nodes":[{"id":"start","data":{"type":"start","title":%q}},{"id":"lookup","data":{"type":"tool","provider_type":"workflow","provider_id":%q,"tool_name":"lookup","title":"Lookup"}}],"edges":[{"source":"start","target":"lookup"}]},"features":{}}`, marker, id)
}

func (f *fixture) registerPackageTool(provider, name, ref string) string {
	f.t.Helper()
	path := f.workflow("workflow")
	app := strings.Split(path, "/")[2]
	f.call("POST", path+"/draft", toolDraft(ref, "pinned_"+name), 200)
	f.call("POST", path+"/publish", "{}", 200)
	pgtest.Exec(f.t, f.db, `INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,label,icon,description,parameter_configuration,version,privacy_policy)
 SELECT $1,$2,$3,$4,$5,'Title','{"content":"📄","background":"#fff"}','Reads docs','[]',version,'Terms' FROM workflows WHERE app_id=$4 AND version<>'draft'`, provider, f.tenant, f.account, app, name)
	pgtest.Exec(f.t, f.db, `INSERT INTO tool_label_bindings(tool_id,tool_type,label_name) VALUES($1,'workflow','search')`, provider)
	return app
}

type toolBundleAccess struct {
	creationAccess
	denied  string
	checked []string
}

func (a *toolBundleAccess) CheckAccess(_ context.Context, _, _, scene, kind, id string) (bool, error) {
	if scene == "app_import_export_dsl" && kind == "app" {
		a.checked = append(a.checked, id)
		return id != a.denied, nil
	}
	return true, nil
}

func TestWorkflowToolBundleExport(t *testing.T) {
	f := setup(t)
	first, second := uuid.NewString(), uuid.NewString()
	child := f.registerPackageTool(first, "lookup", second)
	f.registerPackageTool(second, "related", first)
	path := f.workflow("workflow")
	root := strings.Split(path, "/")[2]
	f.call("POST", path+"/draft", toolDraft(first, "root"), 200)
	export := func() *dsl.AppArchive {
		t.Helper()
		status, blob, err := f.send("GET", "/apps/"+root+"/export", "")
		if err != nil || status != 200 {
			t.Fatalf("%d %v %s", status, err, blob)
		}
		app, _, err := f.apps.PackageLimits.ReadPackage(t.Context(), bytes.NewReader(blob), int64(len(blob)))
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	alt := "/apps/" + child + "/workflows"
	hash := f.call("GET", alt+"/draft", "", 200)["hash"]
	f.call("POST", alt+"/draft", fmt.Sprintf(`{"hash":%q,`, hash)+toolDraft(uuid.NewString(), "latest")[1:], 200)
	f.call("POST", alt+"/publish", "{}", 200)
	app := export()
	if len(app.Tools) != 2 || app.Tools[0].ProviderID != first || app.Tools[1].ProviderID != second || app.Tools[0].Privacy != "Terms" || !slices.Equal(app.Tools[0].Labels, []string{"search"}) {
		t.Fatal(app.Tools)
	}
	nested, err := f.apps.PackageLimits.OpenWorkflowTool(t.Context(), app, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer nested.Close()
	if !strings.Contains(nested.DSL, "pinned_lookup") || strings.Contains(nested.DSL, "latest") || len(nested.Tools) > 0 {
		t.Fatal(nested.DSL)
	}
	f.apps.PackageLimits.Tools = 1
	f.call("GET", "/apps/"+root+"/export", "", 413)
	f.apps.PackageLimits.Tools = 20
	pgtest.Exec(t, f.db, `UPDATE apps SET maintainer=$1 WHERE id=$2`, uuid.NewString(), child)
	access := &toolBundleAccess{denied: child}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	denied := export()
	if !slices.Equal(access.checked, []string{root, child}) || len(denied.Tools) > 0 || !strings.Contains(denied.DSL, first) {
		t.Fatal(access.checked, denied.Tools)
	}
	access.denied = ""
	pgtest.Exec(t, f.db, `UPDATE tool_workflow_providers SET version='unavailable' WHERE id=$1`, second)
	if got := export(); len(got.Tools) != 1 || got.Tools[0].ProviderID != first {
		t.Fatal(got.Tools)
	}
}
