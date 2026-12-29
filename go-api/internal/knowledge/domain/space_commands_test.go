package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestKnowledgeSpaceCommands(t *testing.T) {
	id := uuid.NewString()
	for _, tc := range []struct {
		input string
		valid bool
	}{
		{`"command":"spaces"`, true},
		{`"command":"spaces","space":"Guide"`, false},
		{`"command":"tree","space":"kb","path":"/knowledge/manual","cursor":null`, true},
		{`"command":"ls","space":"kb","path":"/knowledge","cursor":""`, false},
		{`"command":"ls","space":"kb","path":"/knowledge/../private"`, false},
		{`"command":"stat","space":"kb","path":"/knowledge/%2f"`, false},
		{`"command":"stat","space":"kb","path":"/knowledge","limit":10`, false},
		{`"command":"diff","space":"kb","old_path":"/knowledge/a","new_path":"/knowledge/b"`, true},
		{`"command":"search","space":"kb","query":"manual"`, true},
		{`"command":"search","space":"kb","image_file_ids":["` + id + `","` + id + `"]`, false},
		{`"command":"open","space":"kb","node_id":"` + id + `","receipt_id":null`, true},
		{`"command":"open","space":"kb","node_id":"` + id + `","receipt_id":"kfs_12345678901234567890123456789012"`, false},
		{`"command":"image","space":"kb","receipt_id":"kfs_12345678901234567890123456789012","item_id":"page-1"`, true},
		{`"command":"image","space":"kb","receipt_id":"kfs_12345678901234567890123456789012","item_id":".."`, false},
		{`"command":"write","space":"kb","path":"/knowledge/file"`, false},
	} {
		var c domain.SpaceCommand
		err := json.Unmarshal([]byte(`{"command_id":"`+id+`",`+tc.input+`}`), &c)
		if (err == nil) != tc.valid || err == nil && (c.Depth != 2 || c.Limit != 10 || c.Version != 1) {
			t.Error(tc.input, err)
		}
	}
}
