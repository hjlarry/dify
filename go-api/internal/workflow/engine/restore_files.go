package engine

// All values here belong to a freshly decoded snapshot. Refresh only links,
// before sharing immutable bindings with other frames or any executor.
func (r *run) refresh(raw any) (any, error) {
	if r.engine.FileURL == nil {
		return raw, nil
	}
	var err error
	switch v := raw.(type) {
	case File:
		v.URL, err = r.engine.FileURL(r.ctx, v)
		if err != nil || v.URL == "" {
			return nil, ErrCheckpoint
		}
		if v.TransferMethod == "remote_url" && v.Reference != "" {
			v.RemoteURL = v.URL
		}
		return v, nil
	case Value:
		v.data, err = r.refresh(v.data)
		return v, err
	case []any:
		for i, item := range v {
			v[i], err = r.refresh(item)
			if err != nil {
				return nil, err
			}
		}
	case Fields:
		for k, item := range v {
			v[k], err = r.refresh(item)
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
