package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) settingsToken() string {
	return d.JSON("POST", personalEndpoint, object{"name": "Console only", "expiration": "never", "workspace_scope": object{"mode": "all"}, "resource_scope": object{"mode": "none"}}, 201)["secret"].(string)
}

func TestOpenSettings(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "APP_WEB_URL=http://public.example")
	d.start("api")
	d.Login()
	token := d.settingsToken()
	for _, mode := range []string{"workflow", "advanced-chat", "chat", "agent-chat", "agent"} {
		id := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,use_icon_as_answer_icon,api_rpm)
        VALUES($1,$2,'Settings',$3,true,false,true,42)`, id, d.Tenant, mode)
		pgtest.Exec(t, db, `INSERT INTO sites(app_id,title,default_language,code,custom_disclaimer,customize_token_strategy)
            VALUES($1,'Site','en-US','testcode','','not_allow')`, id)
		if mode == "agent" {
			pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,app_id,name,description,role,scope,source)
             VALUES(gen_random_uuid(),$1,$2,'Settings','','','roster','agent_app')`, d.Tenant, id)
		}
		path := openPrefix + "/apps/" + id
		apiPath := path + "/service-api"
		segment := "chat"
		if mode == "workflow" || mode == "agent" {
			segment = mode
		}
		if mode == "agent" {
			apiPath += "/agent"
		}
		api := d.json(token, "GET", apiPath, nil, 200)
		if api["enabled"] != false || !strings.HasSuffix(api["base_url"].(string), "/v1") {
			t.Fatal(api)
		}
		detail := d.json(token, "GET", path+"/app-info/"+mode, nil, 200)
		if detail["name"] != "Settings" || detail["mode"] != nil || (detail["use_icon_as_answer_icon"] == true) != (mode != "workflow") {
			t.Fatal(detail)
		}
		edit := path + "/app-info/" + mode
		if mode == "agent" {
			role := strings.Repeat("助", 255)
			if data := d.json(token, "PATCH", edit, object{"role": role}, 200); data["role"] != role {
				t.Fatal("role truncated")
			}
			d.json(token, "PATCH", edit, object{"role": role + "手"}, 422)
			if data := d.json(token, "GET", edit, nil, 200); data["role"] != role {
				t.Fatal("failed patch changed role")
			}
		}
		input := object{"description": "说明", "icon_type": "link", "icon": "https://example.org/logo", "max_active_requests": "3.0"}
		if mode != "workflow" {
			input["use_icon_as_answer_icon"] = false
		}
		got := d.json(token, "PATCH", edit, input, 200)
		if got["description"] != "说明" || got["icon_type"] != "link" || got["name"] != "Settings" || got["max_active_requests"] != float64(3) {
			t.Fatal(got)
		}
		got = d.json(token, "PATCH", edit, object{"name": "Next", "description": nil, "max_active_requests": 0}, 200)
		if got["description"] != "说明" || got["icon"] != input["icon"] || got["name"] != "Next" || got["max_active_requests"] != float64(0) {
			t.Fatal(got)
		}
		bad := d.json(token, "PATCH", edit, object{"name": "", "icon_type": "bad", "max_active_requests": -1, "extra": "x"}, 422)
		if len(bad["details"].([]any)) != 4 {
			t.Fatal(bad)
		}
		if mode == "workflow" {
			d.json(token, "PATCH", edit, object{"use_icon_as_answer_icon": true}, 422)
			d.json(token, "PATCH", edit, object{"max_active_requests": 3.5}, 422)
			d.json(token, "PATCH", edit, object{"description": strings.Repeat("例", 401)}, 422)
			d.json(token, "PATCH", edit, object{"max_active_requests": "3.5"}, 422)
		}
		site := d.json(token, "GET", path+"/webapp/"+mode, nil, 200)
		if site["url"] != "http://public.example/"+segment+"/testcode" || site["access_token"] != "testcode" || site["enabled"] != (mode != "agent") ||
			(site["show_workflow_steps"] == true) != (mode == "workflow" || mode == "advanced-chat") {
			t.Fatal(site)
		}
		page := path + "/webapp/" + mode
		reset := path + "/webapp:reset"
		if mode == "agent" {
			reset = path + "/webapp/agent:reset"
		}
		update := object{"title": "新版", "default_language": "zh-Hans", "enabled": false}
		if mode != "workflow" {
			update["input_placeholder"] = "请输入"
			update["chat_color_theme_inverted"] = "on"
		}
		if mode == "workflow" || mode == "advanced-chat" {
			update["show_workflow_steps"] = false
		}
		changed := d.json(token, "PATCH", page, update, 200)
		if changed["enabled"] != false || changed["title"] != "新版" || changed["default_language"] != "zh-Hans" || changed["show_workflow_steps"] == true ||
			mode != "workflow" && changed["input_placeholder"] != "请输入" {
			t.Fatal(changed)
		}
		d.json(token, "PATCH", page, object{"default_language": "invalid", "title": "bad"}, 422)
		rotated := d.json(token, "POST", reset, nil, 200)
		if len(rotated) != 3 || len(rotated["access_token"].(string)) != 16 {
			t.Fatal(rotated)
		}
		if next := d.json(token, "GET", page, nil, 200); next["access_token"] != rotated["access_token"] || next["title"] != "新版" {
			t.Fatal(next)
		}
		if mode == "agent" && (site["access_ready"] != false || api["api_rpm"] != float64(42) || api["access_ready"] != false) {
			t.Fatal(site, api)
		}
		if mode == "agent" {
			if denied := d.json(token, "PATCH", apiPath, object{"enabled": true}, 409); denied["code"] != "agent_not_published" {
				t.Fatal(denied)
			}
		} else {
			if enabled := d.json(token, "PATCH", apiPath, object{"enabled": "yes"}, 200); enabled["enabled"] != true {
				t.Fatal(enabled)
			}
			if get := d.json(token, "GET", apiPath, nil, 200); get["enabled"] != true {
				t.Fatal(get)
			}
			d.json(token, "GET", path, nil, 403)
			if off := d.json(token, "PATCH", apiPath, object{"enabled": 0}, 200); off["enabled"] != false {
				t.Fatal(off)
			}
		}
		if mode == "workflow" {
			if mismatch := d.json(token, "GET", path+"/webapp/chat", nil, 422); mismatch["code"] != "app_mode_mismatch" {
				t.Fatal(mismatch)
			}
			d.json(token, "GET", path+"/service-api/agent", nil, 422)
			_, resources := d.personal("")
			d.json(resources, "GET", path+"/app-info/workflow", nil, 403)
			d.json(resources, "GET", apiPath, nil, 403)
			d.json(resources, "PATCH", apiPath, object{"enabled": true}, 403)
			for _, tc := range []struct {
				value   object
				problem string
			}{
				{object{}, "missing"}, {object{"enabled": nil}, "bool_type"}, {object{"enabled": 2}, "bool_parsing"}, {object{"enabled": true, "x": 1}, "extra_forbidden"},
			} {
				out := d.json(token, "PATCH", apiPath, tc.value, 422)
				if out["details"].([]any)[0].(object)["type"] != tc.problem {
					t.Fatal(out)
				}
			}
			if get := d.json(token, "GET", apiPath, nil, 200); get["enabled"] != false {
				t.Fatal(get)
			}
		}
	}
}

func (d *deployment) guestPassport(code string, want int) {
	d.T.Helper()
	request, err := http.NewRequestWithContext(d.T.Context(), "GET", d.URL+"/api/passport?user_id=visitor", nil)
	if err != nil {
		d.T.Fatal(err)
	}
	request.Header.Set("X-App-Code", code)
	client := &http.Client{Transport: d.Client.Transport, Timeout: d.Client.Timeout}
	res, err := client.Do(request)
	if err != nil {
		d.T.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var data object
	if err = json.NewDecoder(res.Body).Decode(&data); err != nil || res.StatusCode != want || (data["access_token"] != nil) != (want == 200) {
		d.T.Fatal(res.StatusCode, err)
	}
}

func TestOpenWebAppRotation(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	app, key := d.publish(graphLLM)
	admin := d.settingsToken()
	base := openPrefix + "/apps/" + app + "/webapp"
	old := d.json(admin, "GET", base+"/workflow", nil, 200)["access_token"].(string)
	d.guestPassport(old, 200)
	next := d.json(admin, "POST", base+":reset", nil, 200)["access_token"].(string)
	d.guestPassport(old, 404)
	d.guestPassport(next, 200)
	d.json(admin, "PATCH", base+"/workflow", object{"enabled": false}, 200)
	d.guestPassport(next, 404)
	d.json(key, "GET", "/v1/parameters", nil, 200)
}

func TestConsoleSettings(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	app, key := d.publish(graphLLM)
	admin := d.settingsToken()
	path := "apps/" + app
	changed := d.JSON("POST", path+"/site", object{
		"title": "集成", "customize_token_strategy": "allow", "default_language": "zh-Hans",
		"show_workflow_steps": false, "prompt_public": true, "customize_domain": "example.org", "description": "Draft",
	}, 200)
	code := changed["access_token"].(string)
	if len(changed) != 17 || changed["app_id"] != app || changed["code"] != code || changed["customize_domain"] != "example.org" ||
		changed["prompt_public"] != true || changed["show_workflow_steps"] != false {
		t.Fatal(changed)
	}
	d.JSON("POST", path+"/site", object{"default_language": "zz"}, 422)
	d.JSON("POST", path+"/site", object{"customize_token_strategy": "zz"}, 422)
	d.JSON("POST", path+"/site", object{"icon_type": "image", "icon": uuid.NewString()}, 400)
	page := d.json(admin, "GET", openPrefix+"/"+path+"/webapp/workflow", nil, 200)
	if page["access_token"] != code || page["title"] != "集成" || page["show_workflow_steps"] != false || page["default_language"] != "zh-Hans" {
		t.Fatal(page)
	}
	d.guestPassport(code, 200)
	reset := d.JSON("POST", path+"/site/access-token-reset", nil, 200)
	next := reset["access_token"].(string)
	if reset["title"] != "集成" || next == code || reset["code"] != next {
		t.Fatal(reset)
	}
	d.guestPassport(code, 404)
	d.guestPassport(next, 200)
	d.JSON("POST", path+"/api-enable", object{"enable_api": false, "enable_site": false}, 200)
	d.guestPassport(next, 200)
	d.json(key, "GET", "/v1/parameters", nil, 403)
	d.JSON("POST", path+"/api-enable", object{"enable_api": true}, 200)
	d.JSON("POST", path+"/site-enable", object{"enable_site": false, "enable_api": false}, 200)
	d.guestPassport(next, 404)
	d.json(key, "GET", "/v1/parameters", nil, 200)
	d.JSON("POST", path+"/site-enable", object{"enable_site": true}, 200)
	d.guestPassport(next, 200)
}
