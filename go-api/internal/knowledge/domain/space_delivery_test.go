package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSpacePublication(t *testing.T) {
	id := uuid.NewString()
	job := Object{"id": strings.ToUpper(id), "type": "document.compile", "payload": Object{"attemptId": strings.ReplaceAll(id, "-", "")}, "priority": "high", "runAfter": nil}
	data, _ := json.Marshal(job)
	pub, err := ParseSpacePublication(data)
	if err != nil || pub.Delivery.ID != id || pub.Delivery.Payload["attemptId"] != id || pub.Delivery.Attempts != 1 || pub.Queue(true) != SpacePriorityQueue || pub.Queue(false) != SpaceDocumentQueue {
		t.Fatal(pub, err)
	}
	encoded, _ := json.Marshal(pub.Delivery)
	if strings.Contains(string(encoded), "priority") || strings.Contains(string(encoded), "runAfter") {
		t.Fatal(string(encoded))
	}
	now := time.Unix(200000, 0)
	pub.RunAfter = now.Add(24 * time.Hour).UnixMilli()
	if at, err := pub.Due(now); err != nil || !at.Equal(now.Add(24*time.Hour)) {
		t.Fatal(at, err)
	}
	pub.RunAfter++
	if _, err := pub.Due(now); !errors.Is(err, ErrSpaceSchedule) {
		t.Fatal(err)
	}
	for field, values := range map[string][]any{
		"id": {nil, "bad", 32}, "priority": {nil, "fast", true}, "attempts": {0, 100001, true, "1", json.Number("1.0")},
		"type": {"other", "quality.page-index-findability"}, "runAfter": {-1, 1.2, "now", true, 1 << 53},
		"payload": {Object{}, Object{"attemptId": id, "scope": "tenant"}, Object{"attemptId": "?"}}, "owner": {id},
	} {
		old, exists := job[field]
		for _, value := range values {
			job[field] = value
			data, _ = json.Marshal(job)
			if _, err := ParseSpacePublication(data); !errors.Is(err, ErrSpaceLocator) {
				t.Fatal(field, value, err)
			}
		}
		if exists {
			job[field] = old
		} else {
			delete(job, field)
		}
	}
	job["type"] = "quality.page-index-findability"
	for _, n := range []int{0, 1, 128, 129} {
		job["payload"] = Object{"compilationAttemptId": id, "publicationFingerprint": strings.Repeat("标", n)}
		data, _ = json.Marshal(job)
		pub, err := ParseSpacePublication(data)
		if (n == 1 || n == 128) != (err == nil) || pub.Queue(true) != SpaceMaintenanceQueue {
			t.Fatal(n, err)
		}
	}
}
