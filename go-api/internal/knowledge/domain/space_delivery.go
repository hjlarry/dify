package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	SpaceFrameBytes             = 16384
	SpaceDocumentQueue          = "knowledge_fs_document"
	SpacePriorityQueue          = "knowledge_fs_priority_document"
	SpaceMaintenanceQueue       = "knowledge_fs_maintenance"
	MaxSpaceTime          int64 = 1<<53 - 1
)

var ErrSpaceLocator = errors.New("invalid KnowledgeFS background locator")
var ErrSpaceSchedule = errors.New("invalid KnowledgeFS background schedule")

// The service and worker exchange only immutable job locators. The external
// executor reloads the workspace and document from its authoritative database.
type SpaceDelivery struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Payload  map[string]string `json:"payload"`
	Attempts int               `json:"attempts"`
}

type SpacePublication struct {
	Delivery SpaceDelivery
	RunAfter int64
	High     bool
}

func (j SpacePublication) Queue(cloud bool) string {
	if j.Delivery.Type != "document.compile" {
		return SpaceMaintenanceQueue
	}
	if cloud && j.High {
		return SpacePriorityQueue
	}
	return SpaceDocumentQueue
}

func (j SpacePublication) Due(now time.Time) (time.Time, error) {
	if j.RunAfter > now.Add(24*time.Hour).UnixMilli() {
		return time.Time{}, ErrSpaceSchedule
	}
	if j.RunAfter <= now.UnixMilli() {
		return now, nil
	}
	return time.UnixMilli(j.RunAfter), nil
}

func (d SpaceDelivery) Valid() bool {
	id, err := uuid.Parse(d.ID)
	if err != nil || id.String() != d.ID || d.Attempts < 1 || d.Attempts > 100000 {
		return false
	}
	key := "attemptId"
	switch d.Type {
	case "document.compile":
		if len(d.Payload) != 1 {
			return false
		}
	case "quality.page-index-findability":
		key = "compilationAttemptId"
		n := utf8.RuneCountInString(d.Payload["publicationFingerprint"])
		if len(d.Payload) != 2 || n == 0 || n > 128 {
			return false
		}
	default:
		return false
	}
	attempt, err := uuid.Parse(d.Payload[key])
	return err == nil && attempt.String() == d.Payload[key]
}

func spaceJSON(data []byte) (Object, bool) {
	var raw Object
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if !utf8.Valid(data) || dec.Decode(&raw) != nil || raw == nil || dec.Decode(new(any)) != io.EOF {
		return nil, false
	}
	return raw, true
}

func ParseSpacePublication(data []byte) (SpacePublication, error) {
	var bad SpacePublication
	if len(data) > SpaceFrameBytes {
		return bad, ErrSpaceLocator
	}
	raw, ok := spaceJSON(data)
	if !ok {
		return bad, ErrSpaceLocator
	}
	job := SpacePublication{}
	d := &job.Delivery
	d.Attempts = 1
	for k, v := range raw {
		switch k {
		case "id":
			value, _ := v.(string)
			id, err := uuid.Parse(value)
			if err != nil {
				return bad, ErrSpaceLocator
			}
			d.ID = id.String()
		case "type":
			d.Type, _ = v.(string)
		case "priority":
			if v != "normal" && v != "high" {
				return bad, ErrSpaceLocator
			}
			job.High = v == "high"
		case "attempts", "runAfter":
			if k == "runAfter" && v == nil {
				continue
			}
			num, ok := v.(json.Number)
			n, err := num.Int64()
			if !ok || err != nil || n < 0 || n > MaxSpaceTime {
				return bad, ErrSpaceLocator
			}
			if k == "attempts" {
				if n < 1 || n > 100000 {
					return bad, ErrSpaceLocator
				}
				d.Attempts = int(n)
			} else {
				job.RunAfter = n
			}
		case "payload":
			m, _ := v.(Object)
			d.Payload = map[string]string{}
			for key, value := range m {
				s, ok := value.(string)
				if !ok {
					return bad, ErrSpaceLocator
				}
				if key == "attemptId" || key == "compilationAttemptId" {
					id, err := uuid.Parse(s)
					if err != nil {
						return bad, ErrSpaceLocator
					}
					s = id.String()
				}
				d.Payload[key] = s
			}
		default:
			return bad, ErrSpaceLocator
		}
	}
	if !d.Valid() {
		return bad, ErrSpaceLocator
	}
	return job, nil
}

// Separate source work from document compilation so a source operation can
// await its own child compilation without occupying that child's worker.
func SpaceOperations() map[string]string {
	const dispatch = "knowledge_fs_dispatch"
	const source = "knowledge_fs_source"
	const research = "knowledge_fs_research"
	return map[string]string{
		"document.dispatch": dispatch, "document.reconcile": SpaceMaintenanceQueue, "document.semantic": SpaceDocumentQueue,
		"page-index.repair": SpaceDocumentQueue, "page-index.upgrade": SpaceMaintenanceQueue,
		"legacy.bootstrap": SpaceMaintenanceQueue, "profile.migrate": SpaceDocumentQueue, "profile.rebuild": SpaceDocumentQueue,
		"profile.backfill": SpaceMaintenanceQueue, "fts.backfill": SpaceMaintenanceQueue, "research.execute": research,
		"deletion.dispatch": dispatch, "deletion.execute": SpaceMaintenanceQueue,
		"upload.cleanup": SpaceMaintenanceQueue, "vector.cleanup": SpaceMaintenanceQueue,
		"source.execute": source, "source.schedule": dispatch, "source.preview": source, "source.legacy-sync": source,
		"quality.replay": research, "tidy.scan": research,
	}
}

type SpaceOutcome struct {
	Outcome  string `json:"outcome"`
	RunAfter *int64 `json:"runAfter"`
}

func (out SpaceOutcome) Valid(delivery bool) bool {
	switch out.Outcome {
	case "completed", "failed":
		return true
	case "retry":
		return out.RunAfter != nil && *out.RunAfter >= 0 && *out.RunAfter <= MaxSpaceTime
	case "unavailable":
		return !delivery
	default:
		return false
	}
}

// SpaceJob is the broker record. Receipt, routing and retry state stay
// outside the frame sent to the executor.
type SpaceJob struct {
	ID        string         `json:"id"`
	Operation string         `json:"operation"`
	Delivery  *SpaceDelivery `json:"delivery,omitempty"`
	Retries   int            `json:"retries"`
	Expires   int64          `json:"expires,omitempty"`
	Queue     string         `json:"-"`
	Receipt   string         `json:"-"`
}

func (j SpaceJob) Valid(id, queue string, cloud bool) bool {
	if j.ID != id || j.Retries < 0 || j.Retries >= 100000 {
		return false
	}
	if j.Delivery == nil {
		return j.Retries <= 5 && j.Expires > 0 && queue != "" && SpaceOperations()[j.Operation] == queue
	}
	if j.Operation != "delivery" || j.Expires != 0 || j.Delivery.ID != id || !j.Delivery.Valid() {
		return false
	}
	return (SpacePublication{Delivery: *j.Delivery, High: queue == SpacePriorityQueue}).Queue(cloud) == queue
}
