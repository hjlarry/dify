package usecase

import (
	"context"
	"net/mail"
	"strconv"
	"strings"
	"time"
)

func (c *Console) AlertDatasetQueue(ctx context.Context, recipients string, pending, threshold int64, at time.Time) error {
	if pending < threshold || recipients == "" || c.Mail == nil {
		return nil
	}
	brand, err := c.mailBrand(ctx)
	if err != nil {
		return err
	}
	values := map[string]string{"queue_name": "dataset", "queue_length": strconv.FormatInt(pending, 10),
		"threshold": strconv.FormatInt(threshold, 10), "alert_time": at.Format("2006-01-02 15:04:05")}
	var first error
	for raw := range strings.SplitSeq(recipients, ",") {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		to := strings.TrimSpace(raw)
		if to == "" {
			continue
		}
		address, err := mail.ParseAddress(to)
		if err == nil {
			msg, e := brand.message("queue_monitor_alert", "en-US", "", address.Address, values)
			if e != nil {
				return e
			}
			err = c.Mail.Send(ctx, msg.ID, msg.To, msg.Subject, msg.HTML)
		}
		if first == nil {
			first = err
		}
	}
	return first
}
