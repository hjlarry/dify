package transport

import (
	"errors"
	"net/http"
	"slices"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func subscriptionBody(w http.ResponseWriter, r *http.Request, apiKey bool) (domain.TriggerPatch, bool, bool) {
	patch := r.Method == http.MethodPatch
	model := "TriggerSubscriptionCreatePayload"
	if apiKey {
		model = "TriggerApiKeySubscriptionCreatePayload"
	} else if patch {
		model = "TriggerSubscriptionUpdatePayload"
	}
	b, ok := httpserver.ReadOpenBody(w, r, model, bodyLimit)
	if !ok {
		return domain.TriggerPatch{}, false, false
	}
	dict := func(name string) object {
		value, present := b.Take(name, false)
		if !present || (patch && value == nil) {
			return nil
		}
		values, ok := value.(object)
		if !ok {
			b.Reject(name, "dict_type", "Input should be a valid dictionary")
		}
		return values
	}
	edit := domain.TriggerPatch{Name: b.String("name", !patch, 0)}
	if edit.Name != nil && *edit.Name == "" {
		b.Reject("name", "string_too_short", "String should have at least 1 character")
	}
	if !apiKey {
		edit.Properties = dict("properties")
	}
	if apiKey || patch {
		edit.Parameters = dict("parameters")
	}
	if patch {
		edit.Credentials = dict("credentials")
	}
	verify := false
	if apiKey {
		edit.Credentials = credentialValues(b)
		if edit.Credentials != nil && len(edit.Credentials) == 0 {
			b.Reject("credentials", "too_short", "Dictionary should have at least 1 item after validation, not 0")
		}
		verify = b.BoolDefault("verify", true)
	}
	if !b.Valid(w) {
		return edit, false, false
	}
	if patch && edit.Empty() {
		b.RejectAt([]any{}, "value_error", "Value error, provide at least one of name, properties, parameters, or credentials")
		return edit, verify, b.ValidFields(w)
	}
	return edit, verify, true
}

func subscriptionFailure(w http.ResponseWriter, err error) error {
	switch {
	case errors.Is(err, domain.ErrSubscriptionNotFound):
		return missingSubscription(w)
	case errors.Is(err, domain.ErrSubscriptionChanged), errors.Is(err, domain.ErrSubscriptionName):
		httpserver.WriteError(w, 409, "trigger_subscription_conflict", err.Error())
	case errors.Is(err, domain.ErrSubscriptionLimit):
		httpserver.WriteError(w, 400, "trigger_subscription_limit_exceeded", err.Error())
	case errors.Is(err, domain.ErrSubscriptionInvalid), errors.Is(err, domain.ErrValidation):
		httpserver.WriteError(w, 400, "invalid_param", domain.ErrSubscriptionInvalid.Error())
	case errors.Is(err, domain.ErrSubscriptionProvider), errors.Is(err, domain.ErrProtocol), errors.Is(err, domain.ErrDaemon):
		httpserver.WriteError(w, 502, "trigger_subscription_provider_error", domain.ErrSubscriptionProvider.Error())
	default:
		return err
	}
	return nil
}

func (a API) writeSubscription(w http.ResponseWriter, r *http.Request, sc domain.Scope, p domain.TriggerProvider, apiKey bool) error {
	ctx := r.Context()
	key := r.PathValue("subscription_id")
	remove := r.Method == http.MethodDelete
	var edit domain.TriggerPatch
	var verify, ok bool
	if !remove {
		edit, verify, ok = subscriptionBody(w, r, apiKey)
		if !ok {
			return nil
		}
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		kind := "unauthorized"
		if apiKey {
			methods := a.triggerView(sc.Tenant, p)["supported_creation_methods"].([]string)
			if !slices.Contains(methods, "APIKEY") {
				httpserver.WriteError(w, 400, "invalid_param", "Provider "+r.PathValue("provider")+" does not support API-key subscriptions.")
				return nil
			}
			kind = "api-key"
		}
		draft, err := a.Service.CreateTriggerDraft(ctx, sc, p.ID, kind)
		if err != nil {
			return subscriptionFailure(w, err)
		}
		key = draft["id"].(string)
		if verify {
			_, err = a.Service.EditTriggerDraft(ctx, sc, p.ID, key, domain.TriggerPatch{Credentials: edit.Credentials}, true)
			if err != nil {
				return subscriptionFailure(w, err)
			}
		}
		if len(edit.Parameters) == 0 {
			edit.Parameters = nil
		}
		if len(edit.Properties) == 0 {
			edit.Properties = nil
		}
		if err = a.Service.BuildTrigger(ctx, sc, p.ID, key, edit); err != nil {
			return subscriptionFailure(w, err)
		}
		status = http.StatusCreated
	} else {
		visible, err := a.Service.VisibleSubscriptions(ctx, sc, p)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(visible, func(row object) bool { return row["id"] == key })
		if index < 0 {
			return subscriptionFailure(w, domain.ErrSubscriptionNotFound)
		}
		row := visible[index]
		if row["credential_type"] == "oauth2" && edit.Credentials != nil {
			oauthOnly(w)
			return nil
		}
		if row["credential_type"] == "unauthorized" && edit.Properties != nil {
			// PATCH changes selected properties. The builder replaces the whole map.
			for field := range row["properties"].(domain.Credentials) {
				if _, changed := edit.Properties[field]; !changed {
					edit.Properties[field] = domain.Hidden
				}
			}
		}
		if err = a.Service.ChangeTrigger(ctx, sc, p.ID, key, edit, remove); err != nil {
			return subscriptionFailure(w, err)
		}
		if remove {
			httpserver.WriteJSON(w, 200, object{"result": "success"})
			return nil
		}
	}
	rows, err := a.Service.VisibleSubscriptions(ctx, sc, p)
	if err != nil {
		return err
	}
	return openSubscription(w, rows, key, status)
}
