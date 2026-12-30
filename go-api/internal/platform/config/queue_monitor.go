package config

import (
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

type QueueMonitor struct {
	Interval   time.Duration
	Threshold  int64
	Recipients string
}

func loadQueueMonitor() (QueueMonitor, error) {
	var m QueueMonitor
	enabled, err := maintenanceEnabled("ENABLE_DATASETS_QUEUE_MONITOR", false)
	if err != nil || !enabled {
		return m, err
	}
	minutes, err := strconv.ParseFloat(strings.TrimSpace(envOr("QUEUE_MONITOR_INTERVAL", "30")), 64)
	if minutes == 0 {
		minutes = 30
	}
	if err != nil || math.IsNaN(minutes) || minutes < 1.0/60 || minutes > float64(math.MaxInt64/int64(2*time.Minute)) {
		return m, errors.New("invalid QUEUE_MONITOR_INTERVAL")
	}
	m.Interval = time.Duration(minutes * float64(time.Minute))
	m.Threshold, err = strconv.ParseInt(strings.TrimSpace(envOr("QUEUE_MONITOR_THRESHOLD", "200")), 10, 64)
	if err != nil || m.Threshold < 0 {
		return m, errors.New("invalid QUEUE_MONITOR_THRESHOLD")
	}
	m.Recipients = os.Getenv("QUEUE_MONITOR_ALERT_EMAILS")
	return m, nil
}
