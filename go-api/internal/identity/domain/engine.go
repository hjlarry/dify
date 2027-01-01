package domain

import (
	"context"
	"hash/fnv"
)

const (
	ClassicEngine = "python"
	GoEngine      = "go"
)

var ErrEngineManager = Reject(403, "permission_denied", "Only a workspace owner or administrator can change the workspace version.")

type EngineRules struct {
	Preference   string
	ForceClassic bool
	Rollout      int
}

// EngineFor assigns whole workspaces. Increasing the percentage never moves
// an existing rollout workspace back to classic.
func (r EngineRules) EngineFor(tenant string) (engine, source string) {
	switch {
	case tenant == "":
		return ClassicEngine, "default"
	case r.ForceClassic:
		return ClassicEngine, "override"
	case r.Preference == ClassicEngine || r.Preference == GoEngine:
		return r.Preference, "preference"
	case r.Rollout > 0 && r.Rollout <= 100:
		bucket := fnv.New32a()
		_, _ = bucket.Write([]byte(tenant))
		if int(bucket.Sum32()%100) < r.Rollout {
			return GoEngine, "rollout"
		}
	}
	return ClassicEngine, "default"
}

// EngineIdentity is used only to identify the workspace for a new request.
// It confers no permissions on the eventual handler.
type EngineIdentity struct {
	Kind  EngineIdentityKind
	Key   string
	AppID string
}

type EngineIdentityKind uint8

const (
	EngineAccount EngineIdentityKind = iota + 1
	EngineService
	EngineDataset
	EngineSite
	EngineForm
	EngineMCP
	EngineKnowledge
	EngineWebhook
	EnginePlugin
)

type EngineStore interface {
	RouteTenant(context.Context, EngineIdentity) (string, error)
	Rules(ctx context.Context, tenant string) (EngineRules, error)
	Choose(ctx context.Context, actor ConsoleSubject, engine string) error
	PendingApprovals(ctx context.Context, tenant string) (int64, error)
}
