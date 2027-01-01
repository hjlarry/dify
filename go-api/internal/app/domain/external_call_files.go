package domain

import (
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Data lives in the object store. Only metadata crosses the commit fence.
type ExternalCallFile struct {
	ID, Key, Name, Media, Origin string
	Size                         int32
	Slot                         *run.FileSlot
}

func (p ExternalPart) IsFile() bool { return p.Data["raw"] != nil || p.Data["url"] != nil }

// Reproduce the original delivery coordinates, independently of the worker
// attempt, local storage prefix or signed provider URL.
func (p ExternalPart) CallFileID(v *ExternalRun) string {
	raw, _ := json.Marshal([]any{externalNullable(v.Task), externalNullable(v.Context), p.Group, p.Index})
	anchor := ExternalDigest(pyjson.Format(raw, true))
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:agent-call:"+v.ID+":"+anchor)).String()
}

// Invalid or conflicting optional labels must not change who owns the file.
func ExternalCallParts(parts []ExternalPart) ([]ExternalPart, []*run.FileSlot) {
	files := []ExternalPart{}
	var slots []*run.FileSlot
	kinds := map[string]string{}
	used := map[run.FileSlot]bool{}
	conflict := map[string]bool{}
	for _, part := range parts {
		if !part.IsFile() {
			continue
		}
		files = append(files, part)
		var label *run.FileSlot
		meta, _ := part.Data["metadata"].(map[string]any)
		if meta != nil {
			slot := run.FileSlot{}
			b, _ := json.Marshal(meta)
			if json.Unmarshal(b, &slot) == nil {
				slot.Name = strings.TrimSpace(slot.Name)
				if slot.Valid() {
					if used[slot] || kinds[slot.Name] != "" && kinds[slot.Name] != slot.Kind {
						conflict[slot.Name] = true
					}
					kinds[slot.Name], used[slot], label = slot.Kind, true, &slot
				}
			}
		}
		slots = append(slots, label)
	}
	for i, slot := range slots {
		if slot != nil && conflict[slot.Name] {
			slots[i] = nil
		}
	}
	return files, slots
}
