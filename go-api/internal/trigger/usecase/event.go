package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

func (s Plugins) event(ctx context.Context, c domain.Callback, b domain.Binding) (runtime, error) {
	var rt runtime
	if b.Provider != c.Provider || b.Subscription != c.Subscription {
		return rt, domain.ErrUnavailable
	}
	sub, err := s.Store.Endpoint(ctx, c.Endpoint)
	if err != nil {
		return rt, err
	}
	if sub.ID != c.Subscription || sub.Tenant != c.Tenant || sub.Provider != c.Provider {
		return rt, domain.ErrUnavailable
	}
	rt, err = s.load(ctx, sub, c.Identifier)
	if err != nil {
		return rt, err
	}
	event, ok := rt.provider.Event(b.Event)
	if !ok {
		return rt, domain.ErrEvent
	}
	params, err := b.Resolve(event)
	if err != nil {
		return rt, err
	}
	rt.request.User, rt.request.Event, rt.request.Parameters = c.Session, b.Event, params
	rt.request.RawHTTP, rt.request.Payload = c.Raw, c.Payload
	return rt, nil
}

func (rt runtime) metadata(c domain.Callback) domain.Fields {
	meta, _ := rt.provider.Declaration["identity"].(domain.Fields)
	light, _ := meta["icon"].(string)
	dark, _ := meta["icon_dark"].(string)
	return domain.Fields{"type": domain.PluginTrigger, "plugin_unique_identifier": rt.provider.Identifier, "endpoint_id": c.Endpoint, "provider_id": c.Provider,
		"event_name": rt.request.Event, "icon_filename": light, "icon_dark_filename": dark}
}

func (s Plugins) invoke(ctx context.Context, rt runtime) (domain.Fields, error) {
	result, err := s.Client.Trigger(ctx, rt.request)
	if err != nil {
		return nil, providerError(err, false)
	}
	if v, ok := result["cancelled"]; ok {
		cancelled, ok := v.(bool)
		if !ok {
			return nil, domain.ErrPluginResponse
		}
		if cancelled {
			return nil, nil
		}
	}
	v, ok := result["variables"]
	if !ok {
		return domain.Fields{}, nil
	}
	switch variables := v.(type) {
	case domain.Fields:
		return variables, nil
	case string:
		values, err := domain.DecodeFields([]byte(variables))
		if err == nil {
			return values, nil
		}
	}
	return nil, domain.ErrPluginResponse
}

func (d Debugger) pluginEvent(ctx context.Context, tenant, request string, b domain.Binding) (domain.Fields, error) {
	if d.Plugins.Store == nil {
		return nil, domain.ErrUnavailable
	}
	c, err := d.Plugins.Store.Callback(ctx, tenant, request, true)
	if errors.Is(err, domain.ErrUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rt, err := d.Plugins.event(ctx, c, b)
	if err != nil {
		return nil, err
	}
	return d.Plugins.invoke(ctx, rt)
}
