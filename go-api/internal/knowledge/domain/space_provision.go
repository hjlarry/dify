package domain

import (
	"encoding/json"
	"slices"

	"github.com/google/uuid"
)

type SpaceCreation struct {
	Owner, Visibility string
	Members           []string
	Request           ProvisionRequest
	Initial           Object
}

type SpaceCreated struct {
	Control            string `json:"control_space_id"`
	State              string `json:"state"`
	OperationID        string `json:"operation_id"`
	ModelSetupRequired bool   `json:"model_setup_required"`
}

func (c *SpaceCreation) Prepare(tenant, owner string) error {
	if c.Visibility == "" {
		c.Visibility = "only_me"
	}
	if !slices.Contains([]string{"only_me", "all_team_members", "partial_members"}, c.Visibility) || (c.Visibility == "partial_members") != (len(c.Members) > 0) || len(c.Members) > 1000 {
		return ErrProductRequest
	}
	c.Owner = owner
	c.Members = append([]string{}, c.Members...)
	slices.Sort(c.Members)
	for i, m := range c.Members {
		id, err := uuid.Parse(m)
		if err != nil || id.String() != m || m == owner || i > 0 && m == c.Members[i-1] {
			return ErrProductRequest
		}
	}
	r := &c.Request
	if r.IdempotencyKey == "" {
		r.IdempotencyKey = uuid.NewString()
	}
	r.Tenant = tenant
	r.Control = uuid.NewString()
	r.OperationID = uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify-kfs-provision:"+tenant+":"+owner+":"+r.IdempotencyKey)).String()
	r.ProvisioningKey = "dify:" + tenant + ":" + r.Slug
	return nil
}

func (c SpaceCreation) Payload() ([]byte, error) {
	r := c.Request
	data := Object{"schema_version": 1, "expected_revision": 0, "idempotency_key": r.IdempotencyKey, "provisioning_key": r.ProvisioningKey,
		"name": r.Name, "slug": r.Slug, "description": r.Description, "icon": r.Icon, "initial_visibility": c.Visibility, "initial_member_account_ids": c.Members}
	if r.Model != nil {
		data["model_intent"] = r.Model
	}
	if r.Profile != nil {
		data["profile_intent"] = r.Profile
	}
	return json.Marshal(data)
}

// A replay returns the original setup decision, even after settings or
// membership have changed. Legacy commands lack an initial access snapshot.
func (c SpaceCreation) Result(control, state string, payload []byte) (SpaceCreated, error) {
	var saved struct {
		Key        string   `json:"idempotency_key"`
		Visibility *string  `json:"initial_visibility"`
		Members    []string `json:"initial_member_account_ids"`
		Model      Object   `json:"model_intent"`
		Profile    struct {
			Rerank struct {
				Enabled bool   `json:"enabled"`
				Model   Object `json:"model"`
			} `json:"rerank"`
		} `json:"profile_intent"`
	}
	if json.Unmarshal(payload, &saved) != nil || saved.Key != c.Request.IdempotencyKey || saved.Visibility == nil && len(c.Members) > 0 ||
		saved.Visibility != nil && (*saved.Visibility != c.Visibility || !slices.Equal(saved.Members, c.Members)) {
		return SpaceCreated{}, ErrProductConflict
	}
	setup := saved.Model == nil || !saved.Profile.Rerank.Enabled || saved.Profile.Rerank.Model == nil
	return SpaceCreated{Control: control, State: state, OperationID: c.Request.OperationID, ModelSetupRequired: setup}, nil
}
