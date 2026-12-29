package acceptance_test

import (
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestConsoleMessageFeedback(t *testing.T) {
	m := monitorSetup(t)
	user := uuid.NewString()
	m.exec(`UPDATE conversations SET from_source='api',from_account_id=NULL,from_end_user_id=$2 WHERE id=$1`, m.conversation, user)
	m.exec(`UPDATE messages SET from_source='api',from_account_id=NULL,from_end_user_id=$2 WHERE id=$1`, m.message, user)
	m.exec(`INSERT INTO message_feedbacks(app_id,conversation_id,message_id,rating,from_source,from_end_user_id)
 VALUES($1,$2,$3,'like','user',$4)`, m.app, m.conversation, m.message, user)
	agent := "agent/" + m.agent + "/feedbacks"
	app := "apps/" + m.app + "/feedbacks"
	post := func(path string, rating any, want int) {
		t.Helper()
		response := m.JSON("POST", path, object{"message_id": m.message, "rating": rating, "content": "review"}, want)
		if want == 200 && response["result"] != "success" {
			t.Error(response)
		}
	}
	post(app, nil, 400)
	post(agent, "bad", 422)
	post("apps/"+m.flow+"/feedbacks", "like", 404)
	post("agent/"+m.caller+"/feedbacks", "like", 404)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() { post([]string{app, agent}[i%2], "like", 200) })
	}
	wg.Wait()
	post(agent, "dislike", 200)
	check := func(n int) {
		t.Helper()
		var count, actor, userRows int
		err := m.Storage.PG.QueryRow(t.Context(), `SELECT count(*),count(*) FILTER(WHERE from_source='admin' AND from_account_id=$2 AND rating='dislike' AND content='review'),
 count(*) FILTER(WHERE from_source='user' AND from_end_user_id=$3 AND rating='like') FROM message_feedbacks WHERE message_id=$1`, m.message, m.Account, user).Scan(&count, &actor, &userRows)
		if err != nil || count != n+1 || actor != n || userRows != 1 {
			t.Fatal(count, actor, userRows, err)
		}
	}
	check(1)
	post(app, nil, 200)
	check(0)
}

func TestConsoleMessageHistory(t *testing.T) {
	m := monitorSetup(t)
	api := "agent/" + m.agent
	app := "apps/" + m.app
	read := func(base, suffix string, status int) object {
		t.Helper()
		return m.JSON("GET", base+suffix, nil, status)
	}
	history := "/chat-messages?conversation_id=" + m.conversation
	detail := "/messages/" + m.message
	m.exec(`INSERT INTO message_agent_thoughts(message_id,position,thought,tool,created_by_role,created_by)
 VALUES($1,1,'thinking','search','account',$2)`, m.message, m.Account)
	m.exec(`INSERT INTO message_files(message_id,type,transfer_method,url,created_by_role,created_by,belongs_to)
 VALUES($1,'image','remote_url','https://images.example/cover.jpg','account',$2,'user')`, m.message, m.Account)
	m.JSON("POST", api+"/feedbacks", object{"message_id": m.message, "rating": "like"}, 200)
	check := func(d object) {
		t.Helper()
		if d["id"] != m.message || d["query"] != "delegate" || d["from_source"] != "console" || d["total_tokens"] != nil || d["total_price"] != nil || d["currency"] != nil {
			t.Fatal(d)
		}
		feedbacks := d["feedbacks"].([]any)
		if len(feedbacks) != 1 || feedbacks[0].(object)["from_account"].(object)["id"] != m.Account || feedbacks[0].(object)["rating"] != "like" {
			t.Fatal(feedbacks)
		}
		files := d["message_files"].([]any)
		if len(files) != 1 || files[0].(object)["url"] != "https://images.example/cover.jpg" || len(d["agent_thoughts"].([]any)) != 1 {
			t.Fatal(d)
		}
	}
	check(read(api, detail, 200))
	check(read(app, detail, 200))
	page := read(api, history, 200)
	if page["limit"] != float64(20) || page["has_more"] != false {
		t.Fatal(page)
	}
	check(page["data"].([]any)[0].(object))
	before, same := uuid.NewString(), uuid.NewString()
	for _, id := range []string{before, same} {
		m.exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,from_account_id)
 SELECT $1,app_id,conversation_id,'{}','older','[]',0,'a',0,'USD','console',created_at-interval '1 minute',from_account_id FROM messages WHERE id=$2`, id, m.message)
	}
	first := read(app, history+"&limit=1&first_id=", 200)
	if first["has_more"] != true || first["data"].([]any)[0].(object)["id"] != m.message {
		t.Fatal(first)
	}
	last := read(api, history+"&limit=1&first_id="+m.message, 200)
	if last["has_more"] != false || len(last["data"].([]any)) != 1 {
		t.Fatal(last)
	}
	if rows := read(app, history+"&first_id="+before, 200)["data"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
	read(api, history+"&first_id="+uuid.NewString(), 404)
	read(api, history+"&limit=0", 422)
	read("agent/"+m.caller, detail, 404)
	read("apps/"+m.flow, history, 404)
	m.exec(`UPDATE conversations SET from_account_id=gen_random_uuid() WHERE id=$1`, m.conversation)
	read(api, history, 404)
	read(app, history, 404)
	check(read(api, detail, 200))
	m.exec(`UPDATE apps SET mode='chat' WHERE id=$1`, m.app)
	if page := read(app, history, 200); len(page["data"].([]any)) != 3 {
		t.Fatal(page)
	}
}
