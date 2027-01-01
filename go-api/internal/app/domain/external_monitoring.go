package domain

import (
	"context"
	"time"
)

type ExternalMonitoring interface {
	ExternalMonitoringApps(context.Context, Scope) ([]View, error)
	ExternalMetrics(context.Context, Scope, ExternalWindow) (View, error)
}

type ExternalWindow struct {
	Start, End time.Time
	Zone       string
	AllApps    bool
	Apps       []string
}

func ExternalDate(value string) (time.Time, error) {
	for _, format := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", time.DateOnly} {
		if t, err := time.Parse(format, value); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, ErrExternalInput
}
