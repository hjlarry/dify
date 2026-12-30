package config

import (
	"errors"
	"strconv"
	"time"
)

type SpaceBackground struct {
	Enabled           bool
	Engine            string
	Interval, Timeout time.Duration
}

func loadSpaceBackground() SpaceBackground {
	timeout, _ := strconv.ParseInt(envOr("KNOWLEDGE_FS_BACKGROUND_TASK_TIMEOUT_SECONDS", "7200"), 10, 32)
	interval, _ := strconv.ParseInt(envOr("KNOWLEDGE_FS_BACKGROUND_POLL_INTERVAL_SECONDS", "5"), 10, 32)
	return SpaceBackground{Enabled: envBool("KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED", false),
		Engine:  envOr("KNOWLEDGE_FS_BACKGROUND_ENGINE_PATH", "/app/knowledge-fs/celery-worker.mjs"),
		Timeout: time.Duration(timeout) * time.Second, Interval: time.Duration(interval) * time.Second}
}

func (c SpaceBackground) Validate() error {
	if c.Enabled && (c.Interval < time.Second || c.Interval > time.Minute || c.Timeout < 5*time.Minute || c.Timeout > 4*time.Hour) {
		return errors.New("KnowledgeFS background work requires a 1–60 second poll interval and 300–14400 second timeout")
	}
	return nil
}
