package domain

import (
	"testing"

	"github.com/google/uuid"
)

func TestPluginToolScope(t *testing.T) {
	id := uuid.NewString()
	o := RunOwner{Tenant: uuid.NewString(), User: id, Mode: "plugin", Role: "end-user"}
	if !o.CanInvokeTool("") || o.CanInvokeTool(id) || o.ToolOwner("") || o.Valid() || o.Principal().Valid() {
		t.Fatal(o)
	}
	for _, edit := range []func(*RunOwner){
		func(v *RunOwner) { v.App = id }, func(v *RunOwner) { v.Conversation = id }, func(v *RunOwner) { v.Workflow = id }, func(v *RunOwner) { v.Run = id },
		func(v *RunOwner) { v.Tenant = "" }, func(v *RunOwner) { v.User = "external-ID" }, func(v *RunOwner) { v.Mode = "agent" }, func(v *RunOwner) { v.Role = "account" },
	} {
		v := o
		edit(&v)
		if v.CanInvokeTool("") {
			t.Fatal(v)
		}
	}
	j := Job{Execution: Execution{Owner: o, Origin: "service-api"}}
	if !j.PluginCallback() {
		t.Fatal(j.Owner)
	}
	for _, edit := range []func(*Job){
		func(v *Job) { v.Message = id }, func(v *Job) { v.Origin = "debugger" }, func(v *Job) { v.Task = id }, func(v *Job) { v.Lease = id }, func(v *Job) { v.PauseID = id },
	} {
		v := j
		edit(&v)
		if v.PluginCallback() {
			t.Fatal(v.Owner)
		}
	}
}
