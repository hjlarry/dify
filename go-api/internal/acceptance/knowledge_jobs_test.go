package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeFSBackgroundPublisher(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=publish", "REDIS_KEY_PREFIX=tasks")
	const base = "/inner/api/knowledge-fs/background/"
	const path = base + "jobs"
	auth := map[string]string{"X-Inner-Api-Key": "publish"}
	id, attempt := uuid.NewString(), uuid.NewString()
	job := object{"id": id, "type": "document.compile", "payload": object{"attemptId": attempt}, "priority": "high", "runAfter": time.Now().Add(time.Hour).UnixMilli()}
	stop := d.start("api")
	d.service("", "GET", base+"health", nil, 404)
	d.service("", "GET", base+"health", nil, 503, auth)
	d.service("", "POST", path, job, 503, auth)
	stop()
	d.env = append(d.env, "KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED=true")
	stop = d.start("api")
	d.service("", "GET", base+"health", nil, 204, auth)
	d.service("", "POST", path, job, 404)
	d.service("", "POST", path, strings.Repeat("z", domain.SpaceFrameBytes+1), 413, auth)
	job["workspace"] = "untrusted"
	d.service("", "POST", path, job, 400, auth)
	delete(job, "workspace")
	due := job["runAfter"]
	job["runAfter"] = time.Now().Add(25 * time.Hour).UnixMilli()
	d.service("", "POST", path, job, 400, auth)
	job["runAfter"] = due
	d.service("", "POST", path, job, 202, auth)
	stop()
	d.start("api")
	d.service("", "POST", path, job, 202, auth)
	// The Community test ignores Cloud-only routing hints. Only the sorted
	// set carries the publication delay, never the external executor's frame.
	const queue = "tasks:go:knowledge-fs:knowledge_fs_document"
	data, err := d.cache.Get(queue + ":body:" + id)
	var stored domain.SpaceJob
	if err != nil || json.Unmarshal([]byte(data), &stored) != nil || stored.Delivery == nil || stored.Delivery.Payload["attemptId"] != attempt || strings.Contains(data, "priority") || strings.Contains(data, "runAfter") {
		t.Fatal(err, stored)
	}
	if score, err := d.cache.ZScore(queue+":due", id); err != nil || int64(score) != due.(int64) {
		t.Fatal(score, err)
	}
}
