package domain

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

type SpaceCommand struct {
	Version int      `json:"version"`
	ID      string   `json:"command_id"`
	Name    string   `json:"command"`
	Space   string   `json:"space"`
	Query   string   `json:"query"`
	Path    string   `json:"path"`
	Old     string   `json:"old_path"`
	New     string   `json:"new_path"`
	Cursor  string   `json:"cursor"`
	Limit   int      `json:"limit"`
	Depth   int      `json:"depth"`
	Node    string   `json:"node_id"`
	Receipt string   `json:"receipt_id"`
	Item    string   `json:"item_id"`
	Images  []string `json:"image_file_ids"`
}

// Distinguish omitted arguments from explicit values. In particular, defaults
// for limits and depth cannot be supplied to unrelated commands.
func (c *SpaceCommand) UnmarshalJSON(raw []byte) error {
	type wire SpaceCommand
	v := wire{Version: 1, Limit: 10, Depth: 2}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &v) != nil || json.Unmarshal(raw, &fields) != nil {
		return ErrRetrieval
	}
	allowed, ok := commandArgs[v.Name]
	if !ok {
		return ErrRetrieval
	}
	for key, value := range fields {
		switch key {
		case "version", "command_id", "command", "space":
		default:
			if !slices.Contains(allowed, key) {
				return ErrRetrieval
			}
		}
		switch key {
		case "version", "limit", "depth", "image_file_ids":
			if string(value) == "null" {
				return ErrRetrieval
			}
		case "cursor", "space", "node_id", "receipt_id", "query", "item_id":
			if string(value) == `""` {
				return ErrRetrieval
			}
		}
	}
	*c = SpaceCommand(v)
	if !c.Valid() {
		return ErrRetrieval
	}
	return nil
}

var commandArgs = map[string][]string{
	"spaces": {}, "capabilities": {},
	"search": {"query", "image_file_ids", "limit"},
	"ls":     {"path", "limit", "cursor"},
	"tree":   {"path", "limit", "cursor", "depth"},
	"find":   {"path", "query", "limit", "cursor"},
	"grep":   {"path", "query", "limit", "cursor"},
	"cat":    {"path", "limit", "cursor"},
	"stat":   {"path"},
	"diff":   {"old_path", "new_path"},
	"open":   {"node_id", "receipt_id"},
	"images": {"receipt_id", "limit", "cursor"},
	"image":  {"receipt_id", "item_id"},
}

func ValidSpaceCommand(name string) bool { _, ok := commandArgs[name]; return ok }

var receiptID = regexp.MustCompile(`^kfs_[a-f0-9]{32}$`)

func readablePath(name string) bool {
	if !strings.HasPrefix(name, "/knowledge/") && name != "/knowledge" || utf8.RuneCountInString(name) > 4096 {
		return false
	}
	for _, part := range strings.Split(name[1:], "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "%\\?#") || strings.IndexFunc(part, func(r rune) bool { return r < 33 }) >= 0 {
			return false
		}
	}
	return true
}
func (c SpaceCommand) Valid() bool {
	if c.Version != 1 || uuid.Validate(c.ID) != nil || c.Limit < 1 || c.Limit > 50 || c.Depth < 1 || c.Depth > 4 || utf8.RuneCountInString(c.Query) > 4000 || utf8.RuneCountInString(c.Cursor) > 8192 || len(c.Images) > 4 {
		return false
	}
	if c.Name == "spaces" {
		return c.Space == ""
	}
	if c.Space == "" || utf8.RuneCountInString(c.Space) > 255 {
		return false
	}
	switch c.Name {
	case "capabilities":
		return true
	case "search":
		ids, err := UniqueIDs(c.Images)
		return err == nil && len(ids) == len(c.Images) && (strings.TrimSpace(c.Query) != "" || len(ids) > 0)
	case "ls", "tree", "cat", "stat":
		return readablePath(c.Path)
	case "find", "grep":
		return readablePath(c.Path) && strings.TrimSpace(c.Query) != "" && (c.Name != "find" || utf8.RuneCountInString(c.Query) <= 240)
	case "diff":
		return readablePath(c.Old) && readablePath(c.New)
	case "open":
		return c.Node == "" && receiptID.MatchString(c.Receipt) || c.Receipt == "" && uuid.Validate(c.Node) == nil
	case "images":
		return receiptID.MatchString(c.Receipt)
	case "image":
		return receiptID.MatchString(c.Receipt) && validResource(c.Item)
	}
	return false
}

type SpaceCitation struct {
	ID       string   `json:"id"`
	Control  string   `json:"control_space_id"`
	Name     string   `json:"space_name"`
	Node     string   `json:"node_id"`
	Document string   `json:"document_asset_id"`
	Hash     string   `json:"artifact_hash"`
	Version  *int     `json:"document_version"`
	Artifact string   `json:"parse_artifact_id"`
	Title    string   `json:"document_title"`
	Page     *int     `json:"page_number"`
	Sections []string `json:"section_path"`
	Start    *int     `json:"start_offset"`
	End      *int     `json:"end_offset"`
}

func validResource(s string) bool {
	return validAlias(s, 512) && s != "." && s != ".." && !strings.ContainsAny(s, "/\\%?#")
}
func (r SpaceCitation) Valid() bool {
	if !receiptID.MatchString(r.ID) || uuid.Validate(r.Control) != nil || !validAlias(r.Name, 120) || !validAlias(r.Node, 512) || !validResource(r.Document) || !validAlias(r.Hash, 255) || len(r.Sections) > 64 || utf8.RuneCountInString(r.Artifact) > 512 || utf8.RuneCountInString(r.Title) > 2000 {
		return false
	}
	if r.Version != nil && *r.Version < 1 || r.Start != nil && *r.Start < 0 || r.End != nil && *r.End < 0 || r.Page != nil && *r.Page < 0 {
		return false
	}
	for _, section := range r.Sections {
		if utf8.RuneCountInString(section) > 1000 {
			return false
		}
	}
	return true
}
