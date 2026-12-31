package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Union of retained 1.21.1 task queues and the Community and Cloud worker
// defaults. Check both old and new routing names during plan transitions.
const queues = `celery api_token dataset dataset_summary priority_dataset mail human_input_delivery
ops_trace ops_trace_v2 app_deletion app_rbac plugin workflow_storage conversation workflow
workflow_professional workflow_team workflow_sandbox schedule_poller schedule_executor
triggered_workflow_dispatcher trigger_refresh_publisher trigger_refresh_executor retention
workflow_based_app_execution workflow_draft_var workflow_archive enterprise_telemetry monitor
knowledge_fs_lifecycle knowledge_fs_upgrade`

func brokerQueues() map[string]bool {
	names := map[string]bool{}
	for _, name := range strings.Fields(queues) {
		names[name] = true
	}
	// Check the old broker even when this deployment no longer runs the
	// optional KnowledgeFS worker, or runs a different edition.
	names[domain.SpacePriorityQueue] = true
	for _, queue := range domain.SpaceOperations() {
		names[queue] = true
	}
	for _, env := range []string{"CELERY_QUEUES", "CELERY_WORKER_QUEUES", "OPS_TRACE_QUEUE"} {
		for _, name := range strings.Split(os.Getenv(env), ",") {
			if name = strings.TrimSpace(name); name != "" {
				names[name] = true
			}
		}
	}
	return names
}

// Read only the sizes of the priority lists and Kombu delivery indexes.
// No message body, delivery tag or result is fetched. A transaction keeps
// dispatch between the ready lists and unacked indexes out of the snapshot.
func checkBroker(ctx context.Context, url, prefix string, logger *slog.Logger) error {
	if !strings.HasPrefix(url, "redis://") && !strings.HasPrefix(url, "rediss://") {
		return errors.New("set CELERY_BROKER_URL to the original standalone Redis broker")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		return errors.New("invalid Redis CELERY_BROKER_URL")
	}
	if prefix != "" {
		prefix += ":"
	}
	client := redis.NewClient(opts)
	defer func() { _ = client.Close() }()
	p := client.TxPipeline()
	lengths := map[string][]*redis.IntCmd{}
	var bindings []string
	for name := range brokerQueues() {
		bindings = append(bindings, prefix+"_kombu.binding."+name)
		for _, suffix := range []string{"", "\x06\x163", "\x06\x166", "\x06\x169"} {
			lengths[name] = append(lengths[name], p.LLen(ctx, prefix+name+suffix))
		}
	}
	bound := p.Exists(ctx, bindings...)
	unacked := p.HLen(ctx, prefix+"unacked")
	index := p.ZCard(ctx, prefix+"unacked_index")
	if _, err = p.Exec(ctx); err != nil {
		return errors.New("cannot inspect the original Redis broker and delivery indexes")
	}
	pending := map[string]int64{}
	for name, buckets := range lengths {
		for _, bucket := range buckets {
			if n := bucket.Val(); n > 0 {
				pending[name] += n
			}
		}
	}
	logger.Info("cutover Redis broker inventory", "queues_checked", len(lengths), "bindings", bound.Val(), "pending", pending, "unacked", unacked.Val(), "unacked_index", index.Val())
	if len(pending) > 0 || unacked.Val() != 0 || index.Val() != 0 {
		return errors.New("drain and reconcile original deliveries before cutover")
	}
	if bound.Val() == 0 {
		return errors.New("no matching Celery bindings, verify broker database and REDIS_KEY_PREFIX")
	}
	return nil
}
