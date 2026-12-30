package domain

import (
	"context"
	"time"
)

type Instance struct {
	Version, ID      string
	Setup, Heartbeat time.Time
	Installed        bool
}
type ReportInstance func(context.Context, Instance, bool, time.Time) bool
