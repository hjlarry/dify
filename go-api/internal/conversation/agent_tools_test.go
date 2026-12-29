package conversation_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestNativeProviderTools(t *testing.T) {
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "management/tool" {
			return false
		}
		lookupDeclaration(w)
		return true
	})
	api, mcp := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer)
 VALUES ($1,$2,$3,'api','{}','openapi','[{"operation_id":"search"},{"operation_id":"detail"}]','','{}','','')`, api, h.c.Tenant, h.c.Account)
	h.exec(`INSERT INTO tool_mcp_providers(id,tenant_id,user_id,name,server_identifier,server_url,server_url_hash,authed,tools)
 VALUES ($1,$2,$3,'mcp','server','opaque','hash',true,'[{"name":"mcp_echo"}]')`, mcp, h.c.Tenant, h.c.Account)
	var soul run.AgentSoul
	soul.Tools.Dify = []obj{
		{"provider_type": "builtin", "provider_id": mock.Provider, "credential_type": "unauthorized"},
		{"provider_type": "api", "provider_id": api},
		{"provider_type": "mcp", "provider_id": mcp, "credential_type": "unauthorized"},
	}
	tools, err := h.s.Workflows.AgentTools(t.Context(), h.c.Tenant, soul)
	if err != nil || len(tools) != 4 || tools[0].Name != "lookup" || tools[1].Name != "search" || tools[2].Name != "detail" || tools[3].Name != "mcp_echo" || tools[3].ID != "server" {
		t.Fatal(tools, err)
	}
	soul.Tools.Dify = soul.Tools.Dify[1:]
	if _, err = h.s.Workflows.AgentTools(t.Context(), uuid.NewString(), soul); err == nil {
		t.Fatal("foreign provider expanded")
	}
}
