package domain

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/walltime"
)

// A Console date range is a half-open UTC interval with local calendar days.
type StatisticRange struct {
	Zone       string
	Start, End time.Time
}

func StatisticDates(zone, start, end string) (StatisticRange, error) {
	r := StatisticRange{Zone: zone}
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		return r, Invalid("Invalid timezone.")
	}
	parse := func(raw, label string) (time.Time, error) {
		if raw == "" {
			return time.Time{}, nil
		}
		t, e := time.Parse("2006-1-2 15:4", raw)
		if e != nil || t.Year() < 1 {
			return time.Time{}, Invalid(fmt.Sprintf("Invalid %s time format: time data '%s' does not match format '%%Y-%%m-%%d %%H:%%M'", label, raw))
		}
		return walltime.Localize(t, loc).UTC(), nil
	}
	if r.Start, err = parse(start, "start"); err != nil {
		return r, err
	}
	if r.End, err = parse(end, "end"); err != nil {
		return r, err
	}
	if !r.Start.IsZero() && !r.End.IsZero() && r.Start.After(r.End) {
		return r, Invalid("start must be earlier than or equal to end")
	}
	return r, nil
}

func CheckStatisticMode(metric, mode string) error {
	var supported string
	switch metric {
	case "average-session-interactions":
		switch mode {
		case "chat", "agent-chat", "advanced-chat", "agent":
			return nil
		}
		supported = "{'chat', 'agent-chat', 'advanced-chat', 'agent'}"
	case "workflow/average-app-interactions":
		if mode == "workflow" {
			return nil
		}
		supported = "{'workflow'}"
	case "average-response-time":
		// This read-only chart can only have data on historical deployments.
		if mode == "completion" {
			return nil
		}
		supported = "{'completion'}"
	default:
		return nil
	}
	return identity.Reject(404, "app_not_found", "App mode is not in the supported list: "+supported)
}

type StatisticDay struct {
	Day                          string
	Count, Unique, Tokens, Likes int64
	Price                        string
	Latency, TPS                 float64
}

// Decimal token costs keep the scale of the database column, including
// the scientific notation that Decimal uses below one millionth.
func statisticPrice(s string) any {
	if s == "" {
		return nil
	}
	amount := strings.TrimPrefix(s, "-")
	if len(amount) == 9 && strings.HasPrefix(amount, "0.000000") {
		return strings.TrimSuffix(s, amount) + amount[8:] + "E-7"
	}
	return s
}

func Rounded(value float64, places int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(value, 'f', places, 64), 64)
	return v
}

func (r StatisticDay) View(metric string) View {
	item := View{"date": r.Day}
	switch metric {
	case "daily-messages":
		item["message_count"] = r.Count
	case "daily-conversations":
		item["conversation_count"] = r.Unique
	case "daily-end-users", "workflow/daily-terminals":
		item["terminal_count"] = r.Unique
	case "token-costs":
		item["token_count"], item["total_price"], item["currency"] = r.Tokens, statisticPrice(r.Price), "USD"
	case "user-satisfaction-rate":
		item["rate"] = Rounded(float64(r.Likes)*1000/float64(r.Count), 2)
	case "tokens-per-second":
		item["tps"] = Rounded(r.TPS, 4)
	case "average-response-time":
		item["latency"] = Rounded(r.Latency*1000, 4)
	case "workflow/daily-conversations":
		item["runs"] = r.Count
	case "workflow/token-costs":
		item["token_count"] = r.Tokens
	case "average-session-interactions", "workflow/average-app-interactions":
		item["interactions"] = math.RoundToEven(float64(r.Count)*100/float64(r.Unique)) / 100
	}
	return item
}
