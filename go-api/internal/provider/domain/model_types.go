package domain

import (
	"encoding/json"
	"time"
)

const (
	ModelRows      = "provider_models"
	DefaultRows    = "tenant_default_models"
	SettingRows    = "provider_model_settings"
	CredentialRows = "provider_model_credentials"
)

type ModelTypeKey struct {
	Tenant, Table, ID, Provider, Model, Credential, Kind string
}

type ModelTypeRecord struct {
	ID, Kind string
	Updated  time.Time
	Original json.RawMessage
}

type ModelCredentialLink struct {
	ID, Credential string
}

type ModelTypePlan struct {
	Winner      ModelTypeRecord
	Losers      []ModelTypeRecord
	Links       []ModelCredentialLink
	Locked      bool
	CacheFailed bool
}

// A canonical row does not automatically win. Match the release's
// (updated_at, id) order, including same-second ties.
func PlanModelTypes(canonical string, rows []ModelTypeRecord) ModelTypePlan {
	winner := -1
	legacy := false
	for i, r := range rows {
		if NormalizeType(r.Kind) != canonical {
			return ModelTypePlan{}
		}
		legacy = legacy || r.Kind != canonical
		if winner < 0 || r.Updated.After(rows[winner].Updated) || r.Updated.Equal(rows[winner].Updated) && r.ID > rows[winner].ID {
			winner = i
		}
	}
	if !legacy {
		return ModelTypePlan{}
	}
	plan := ModelTypePlan{Winner: rows[winner]}
	for i, r := range rows {
		if i != winner {
			plan.Losers = append(plan.Losers, r)
		}
	}
	return plan
}

func (p ModelTypePlan) CacheIDs(k ModelTypeKey) []string {
	var ids []string
	if k.Table == ModelRows {
		for _, row := range p.Losers {
			ids = append(ids, row.ID)
		}
		if p.Winner.ID != "" && p.Winner.Kind != k.Kind {
			ids = append(ids, p.Winner.ID)
		}
	}
	for _, link := range p.Links {
		ids = append(ids, link.ID)
	}
	return ids
}
