package engine

import "context"

// All values here belong to a freshly decoded snapshot. Refresh only links,
// before sharing immutable bindings with other frames or any executor.
func (r *run) refresh(raw any) (any, error) { return refreshFiles(r.ctx, raw, r.engine.FileURL) }
func refreshFiles(ctx context.Context, raw any, link func(context.Context, File) (string, error)) (any, error) {
	if link == nil {
		return raw, nil
	}
	var err error
	switch v := raw.(type) {
	case File:
		v.URL, err = link(ctx, v)
		if err != nil || v.URL == "" {
			return nil, ErrCheckpoint
		}
		if v.TransferMethod == "remote_url" && v.Reference != "" {
			v.RemoteURL = v.URL
		}
		return v, nil
	case Value:
		v.data, err = refreshFiles(ctx, v.data, link)
		return v, err
	case []any:
		for i, item := range v {
			v[i], err = refreshFiles(ctx, item, link)
			if err != nil {
				return nil, err
			}
		}
	case Fields:
		for k, item := range v {
			v[k], err = refreshFiles(ctx, item, link)
			if err != nil {
				return nil, err
			}
		}
	}
	return raw, nil
}

func (r *run) refreshResult(result Result) error {
	for _, fields := range []Fields{result.Inputs, result.Outputs, result.Metadata, result.Process} {
		if _, err := r.refresh(fields); err != nil {
			return err
		}
	}
	return nil
}

// RestoreInputs decodes a host snapshot and obtains new links under the
// caller's current file access policy before publishing any value.
func RestoreInputs(ctx context.Context, data []byte, link func(context.Context, File) (string, error)) (*Pool, error) {
	pool, err := RestorePool(data)
	if err != nil {
		return nil, err
	}
	if link != nil {
		for _, b := range pool.values {
			b.value.data, err = refreshFiles(ctx, b.value.data, link)
			if err != nil {
				return nil, err
			}
		}
	}
	return pool, nil
}

// RestoreValue refreshes temporary file links on a decoded draft variable.
func RestoreValue(ctx context.Context, kind Kind, data []byte, link func(context.Context, File) (string, error)) (Value, error) {
	v, err := DecodeValue(kind, data)
	if err != nil {
		return Value{}, err
	}
	v.data, err = refreshFiles(ctx, v.data, link)
	if err != nil {
		return Value{}, err
	}
	return v, nil
}
