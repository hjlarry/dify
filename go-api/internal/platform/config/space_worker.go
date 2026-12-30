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

type SpaceLifecycle struct {
	Worker, ProvisionReady, FreezeReady bool
	Interval                            time.Duration
	Batch, LeaseSeconds                 int
}

func loadSpaceLifecycle() SpaceLifecycle {
	number := func(name, def string) int {
		value, _ := strconv.ParseInt(envOr("KNOWLEDGE_FS_LIFECYCLE_"+name, def), 10, 32)
		return int(value)
	}
	return SpaceLifecycle{
		Worker:         envBool("KNOWLEDGE_FS_LIFECYCLE_WORKER_ENABLED", false),
		ProvisionReady: envBool("KNOWLEDGE_FS_INTEGRATED_PROVISION_READY", false),
		FreezeReady:    envBool("KNOWLEDGE_FS_LEGACY_ACL_FREEZE_READY", false),
		Interval:       time.Duration(number("POLL_INTERVAL_SECONDS", "15")) * time.Second,
		LeaseSeconds:   number("LEASE_SECONDS", "60"),
		Batch:          number("BATCH_SIZE", "25"),
	}
}

func (c SpaceLifecycle) Ready(capabilities bool) bool {
	return c.Worker && capabilities && c.ProvisionReady && c.FreezeReady
}
func (c SpaceLifecycle) Validate() error {
	if c.Interval < time.Second || c.Interval > 300*time.Second || c.LeaseSeconds < 1 || c.LeaseSeconds > 600 || c.Batch < 1 || c.Batch > 1000 {
		return errors.New("invalid KnowledgeFS lifecycle interval, lease or batch size")
	}
	return nil
}
