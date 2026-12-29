package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type AgentScope struct {
	Owner     RunOwner
	Temporary bool
	// Standalone agents belong to a message task and have no node execution.
	Message, Task, AppAgent, AppVersion string
	DraftKind                           string
	Node, Execution, ToolInvocation     string
	Continue                            bool
	Generation, Branch                  string
}
type AgentWorkspace struct {
	OwnerType, OwnerID, Key string
}

type AgentIteration struct {
	Node     string
	Index    int
	Parallel bool
}

func sessionDigest(key string) string {
	d := sha256.Sum256([]byte(key))
	return hex.EncodeToString(d[:])
}

// AgentBranch matches the compact list of (node_id, index) tuples hashed
// by Dify. Serial Chatflow iterations intentionally share session history.
func AgentBranch(path []AgentIteration, chatflow bool) string {
	var out strings.Builder
	for _, item := range path {
		if chatflow && !item.Parallel {
			continue
		}
		if out.Len() == 0 {
			out.WriteByte('[')
		} else {
			out.WriteByte(',')
		}
		out.WriteByte('[')
		pyjson.Quote(&out, item.Node)
		out.WriteByte(',')
		out.WriteString(strconv.Itoa(item.Index))
		out.WriteByte(']')
	}
	if out.Len() == 0 {
		return ""
	}
	out.WriteByte(']')
	return sessionDigest(out.String())
}

// Workspace uses the node's frozen session policy. Tool calls get independent
// histories even if their caller is a continuing conversation.
func (s AgentScope) VersionKind() string {
	if s.DraftKind != "" {
		return s.DraftKind
	}
	return "snapshot"
}

func (s AgentScope) Workspace(binding string) AgentWorkspace {
	if s.Temporary {
		return AgentWorkspace{"agent_call_context", s.Owner.Conversation, "root"}
	}
	if s.Owner.Mode == "agent" && s.Message != "" {
		if s.DraftKind == "build_draft" {
			return AgentWorkspace{"build_draft", s.AppVersion, "root"}
		}
		return AgentWorkspace{"conversation", s.Owner.Conversation, "root"}
	}
	key := s.Node + ":" + binding
	generation := ""
	if s.Owner.Conversation != "" {
		generation = s.Generation
	}
	if s.ToolInvocation != "" {
		key = "workflow-tool:" + s.ToolInvocation + ":" + key
	} else if generation != "" || s.Branch != "" {
		key += ":" + generation
		if s.Branch != "" {
			key += ":branch:" + s.Branch
		}
		key = "session:" + sessionDigest(key)
	}
	if s.Owner.Conversation != "" && s.ToolInvocation == "" && s.Continue {
		return AgentWorkspace{"conversation", s.Owner.Conversation, key}
	}
	owner := s.Owner.Run
	if owner == "" {
		owner = s.Execution
	}
	return AgentWorkspace{"workflow_run", owner, key}
}
