package config

import (
	"errors"
	"strconv"
)

type GuestCleanup struct {
	Enabled              bool
	Days, Minutes, Batch int
}

func loadGuestCleanup() GuestCleanup {
	// Invalid values must not silently shorten the operator's retention period.
	days, _ := strconv.Atoi(envOr("GUEST_CONNECTION_INACTIVITY_DAYS", "30"))
	minutes, _ := strconv.Atoi(envOr("GUEST_CONNECTION_CLEANUP_INTERVAL_MINUTES", "60"))
	batch, _ := strconv.Atoi(envOr("GUEST_CONNECTION_CLEANUP_BATCH_SIZE", "100"))
	return GuestCleanup{Enabled: envBool("ENABLE_GUEST_CONNECTION_CLEANUP_TASK", false), Days: days, Minutes: minutes, Batch: batch}
}

func (c GuestCleanup) Validate() error {
	if c.Enabled && (c.Days < 1 || c.Days > 36500 || c.Minutes < 1 || c.Minutes > 1440 || c.Batch < 1 || c.Batch > 1000) {
		return errors.New("guest connection cleanup requires 1–36500 days, 1–1440 minutes and a batch size of 1–1000")
	}
	return nil
}
