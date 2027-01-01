package domain

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrCallUnavailable = errors.New("call_unavailable")

type CallTarget struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

func (t CallTarget) Roster() bool { return t.Kind == "dify" || t.Kind == "external" }

type TemporaryPlan struct {
	Snapshot string         `json:"configuration_id"`
	Kind     string         `json:"configuration_kind"`
	Data     map[string]any `json:"data"`
}

type CallConfig struct {
	Snapshot  string         `json:"configuration_id"`
	Targets   []CallTarget   `json:"configured_targets"`
	Temporary bool           `json:"allow_temporary"`
	Uploads   []string       `json:"granted_upload_ids"`
	Entry     *string        `json:"entry_point"`
	Capture   *TemporaryPlan `json:"temporary_configuration"`
}

// CallParent belongs to one server-admitted message, node attempt or child
// dispatch. The client supplies no part of its actor, hierarchy or grants.
type CallParent struct {
	Principal
	ID, Root, Agent, Surface, Conversation, WorkflowRun, Execution, Call, Task, Message string
	Config                                                                              CallConfig
	Deadline                                                                            time.Time
	Native                                                                              string
	Sealed, Closed                                                                      bool
}

func launchID(parts ...string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:agent-call:"+strings.Join(parts, ":"))).String()
}

func AgentMessageLaunch(app, message string) string { return launchID("app", app, message) }

func NewCallParent(s AgentSession, soul AgentSoul, origin string, attempt int, uploads []string) (CallParent, error) {
	o := s.Scope.Owner
	p := CallParent{Principal: o.Principal(), Agent: s.Agent}
	if !p.Principal.Valid() || uuid.Validate(s.Agent) != nil || uuid.Validate(s.SnapshotID) != nil || attempt < 0 {
		return CallParent{}, ErrAgentBinding
	}
	if o.Mode == "agent" {
		if uuid.Validate(o.Conversation) != nil || uuid.Validate(s.Scope.Message) != nil || uuid.Validate(s.Scope.Task) != nil || s.Agent != s.Scope.AppAgent || s.SnapshotID != s.Scope.AppVersion {
			return CallParent{}, ErrAgentBinding
		}
		p.Surface, p.Conversation, p.Message, p.Task = "agent_app", o.Conversation, s.Scope.Message, s.Scope.Task
		p.ID = AgentMessageLaunch(o.App, p.Message)
		p.Root = p.ID
	} else {
		if o.Mode != "advanced-chat" && o.Mode != "workflow" || uuid.Validate(s.Scope.Execution) != nil || uuid.Validate(o.Workflow) != nil || s.Scope.Node == "" {
			return CallParent{}, ErrAgentBinding
		}
		p.Surface, p.Execution, p.WorkflowRun = "workflow", s.Scope.Execution, o.Run
		switch {
		case o.Run == "" && origin == "debugger" && o.Role == "account":
			p.ID = launchID("workflow-node", p.Execution, strconv.Itoa(attempt))
		case uuid.Validate(o.Run) == nil:
			p.ID = launchID("workflow", o.Run, p.Execution, strconv.Itoa(attempt))
		default:
			return CallParent{}, ErrAgentBinding
		}
		p.Root = cmp.Or(o.Run, p.Execution)
	}
	var err error
	p.Config, err = NewCallConfig(s.SnapshotID, soul, origin, uploads)
	if err != nil {
		return CallParent{}, err
	}
	return p, nil
}

func NewCallConfig(snapshot string, soul AgentSoul, origin string, uploads []string) (CallConfig, error) {
	cfg := CallConfig{Snapshot: snapshot, Temporary: soul.Temporary, Targets: []CallTarget{}, Uploads: []string{}}
	switch origin {
	case "service-api", "web-app", "openapi", "trigger":
		cfg.Entry = &origin
	}
	seen := map[string]bool{}
	for _, ref := range soul.Calls {
		kind, _ := ref["kind"].(string)
		id, _ := ref["agent_id"].(string)
		parsed, err := uuid.Parse(id)
		target := CallTarget{Kind: kind, ID: parsed.String()}
		if !target.Roster() || err != nil || seen[parsed.String()] {
			return CallConfig{}, ErrAgentRequest
		}
		seen[parsed.String()] = true
		cfg.Targets = append(cfg.Targets, target)
	}
	slices.SortFunc(cfg.Targets, func(a, b CallTarget) int { return strings.Compare(a.ID, b.ID) })
	for _, id := range uploads {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return CallConfig{}, ErrAgentRequest
		}
		cfg.Uploads = append(cfg.Uploads, parsed.String())
	}
	slices.Sort(cfg.Uploads)
	cfg.Uploads = slices.Compact(cfg.Uploads)
	return cfg, nil
}

func CallCapability(secret, id string) (string, error) {
	u, err := uuid.Parse(id)
	if secret == "" || err != nil || u.String() != id {
		return "", ErrCallUnavailable
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("agent-call-launch-v1:" + id))
	return id + "." + hex.EncodeToString(mac.Sum(nil)), nil
}
func VerifyCallCapability(secret, capability, native string) (string, string, error) {
	id, _, _ := strings.Cut(capability, ".")
	expected, err := CallCapability(secret, id)
	run, parseErr := uuid.Parse(native)
	if err != nil || parseErr != nil || len(capability) != 101 || !hmac.Equal([]byte(capability), []byte(expected)) {
		return "", "", ErrCallUnavailable
	}
	return id, run.String(), nil
}

func (p CallParent) Valid() bool {
	if !p.Principal.Valid() || uuid.Validate(p.ID) != nil || uuid.Validate(p.Root) != nil || uuid.Validate(p.Agent) != nil || uuid.Validate(p.Config.Snapshot) != nil || p.Config.Targets == nil {
		return false
	}
	switch p.Surface {
	case "agent_app":
		if p.WorkflowRun != "" || p.Execution != "" || uuid.Validate(p.Conversation) != nil {
			return false
		}
		if p.Call != "" {
			if p.ID != p.Call || p.Task != "" || p.Message != "" {
				return false
			}
		} else if p.ID != p.Root || p.Task != "" && uuid.Validate(p.Task) != nil || p.Message != "" && uuid.Validate(p.Message) != nil {
			return false
		}
	case "workflow":
		if p.Call != "" || p.Task != "" || p.Message != "" || p.Conversation != "" || uuid.Validate(p.Execution) != nil || p.Root != cmp.Or(p.WorkflowRun, p.Execution) {
			return false
		}
	default:
		return false
	}
	if v := p.Config.Entry; v != nil && *v != "service-api" && *v != "openapi" && *v != "web-app" && *v != "trigger" {
		return false
	}
	if v := p.Config.Capture; v != nil && (v.Snapshot != p.Config.Snapshot || v.Kind == "" || v.Data == nil || !p.Config.Temporary) {
		return false
	}
	seen := map[string]bool{}
	for _, t := range p.Config.Targets {
		if !t.Roster() || uuid.Validate(t.ID) != nil || seen[t.ID] {
			return false
		}
		seen[t.ID] = true
	}
	for _, id := range p.Config.Uploads {
		if uuid.Validate(id) != nil {
			return false
		}
	}
	return true
}

// CallLaunch is private host state. Native retains the original spelling
// from the runner for matching receipts in the session snapshot.
type CallLaunch struct {
	Parent CallParent
	Native string
}
