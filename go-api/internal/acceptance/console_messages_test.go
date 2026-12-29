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
