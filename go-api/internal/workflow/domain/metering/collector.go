package metering

import "time"

func (d *Delivery) collector(start, now time.Time) error {
	if d.Type != "collector_checkpoint" && d.Type != "collector_retention_gap" {
		return Failure("unsupported_application_event")
	}
	if d.Timestamp != nil {
		at, err := Timestamp(*d.Timestamp)
		if err != nil {
			return err
		}
		if at.Before(start) {
			return nil
		}
		d.Occurred = at
	}
	p := d.Payload
	if d.Type == "collector_checkpoint" {
		lower, err := Timestamp(p["window_start"])
		if err != nil {
			return err
		}
		upper, err := Timestamp(p["window_end"])
		if err != nil {
			return err
		}
		scan, err := Timestamp(p["scan_started_at"])
		if err != nil {
			return err
		}
		_, pages := integer(p["pages"], 1)
		_, events := integer(p["events"], 0)
		if p["completed"] != true || (p["mode"] != "incremental" && p["mode"] != "full") || !pages || !events ||
			lower.Before(start) || upper.Before(lower) || scan.Before(upper) || scan.After(now) {
			return Failure("invalid_collector_checkpoint")
		}
		d.Occurred = upper
	} else {
		lower, err := Timestamp(p["uncovered_start"])
		if err != nil {
			return err
		}
		upper, err := Timestamp(p["uncovered_end"])
		if err != nil {
			return err
		}
		if lower.Before(start) || !upper.After(lower) || d.Occurred.Before(upper) || p["assumed_retention_seconds"] == nil {
			return Failure("invalid_collector_retention_gap")
		}
		if _, ok := integer(p["assumed_retention_seconds"], 1); !ok {
			return Failure("invalid_provider_quantity")
		}
	}
	d.Canonical = map[string]any{"id": d.ID, "source": d.Source, "type": d.Type, "timestamp": d.Timestamp,
		"sandbox_id": d.Sandbox, "execution_id": d.Execution, "payload": p}
	return nil
}
