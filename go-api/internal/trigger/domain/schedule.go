package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type Schedule struct{ Expression, Zone string }

type visual struct {
	Minute   *int     `json:"on_minute"`
	Time     *string  `json:"time"`
	Weekdays []string `json:"weekdays"`
	Days     []any    `json:"monthly_days"`
}

// ScheduleData converts the editor's 12-hour configuration to the stored
// five-field expression. Next performs calendar and zone validation.
func ScheduleData(data []byte) (Schedule, error) {
	var cfg struct {
		Mode, Frequency, Timezone string
		Expression                string          `json:"cron_expression"`
		Visual                    json.RawMessage `json:"visual_config"`
	}
	cfg.Mode, cfg.Timezone = "visual", "UTC"
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Schedule{}, ErrSchedule
	}
	s := Schedule{Zone: cfg.Timezone}
	switch cfg.Mode {
	case "cron":
		if cfg.Expression == "" {
			return s, ErrSchedule
		}
		s.Expression = cfg.Expression
	case "visual":
		minute, at := 0, "12:00 AM"
		v := visual{Minute: &minute, Time: &at}
		if len(cfg.Visual) > 0 && json.Unmarshal(cfg.Visual, &v) != nil {
			return s, ErrSchedule
		}
		var err error
		s.Expression, err = v.cron(cfg.Frequency)
		if err != nil {
			return s, err
		}
	default:
		return s, ErrSchedule
	}
	return s, nil
}

func (v visual) cron(frequency string) (string, error) {
	if v.Minute != nil && (*v.Minute < 0 || *v.Minute > 59) {
		return "", ErrSchedule
	}
	if frequency == "hourly" {
		if v.Minute == nil {
			return "", ErrSchedule
		}
		return fmt.Sprintf("%d * * * *", *v.Minute), nil
	}
	if v.Time == nil {
		return "", ErrSchedule
	}
	parts := strings.Fields(strings.ToUpper(*v.Time))
	if len(parts) != 2 || parts[1] != "AM" && parts[1] != "PM" {
		return "", ErrSchedule
	}
	hour, minute, _ := strings.Cut(parts[0], ":")
	h, err := number(hour, 1, 12, nil)
	if err != nil {
		return "", err
	}
	m, err := number(minute, 0, 59, nil)
	if err != nil {
		return "", err
	}
	h %= 12
	if parts[1] == "PM" {
		h += 12
	}
	prefix := fmt.Sprintf("%d %d ", m, h)
	switch frequency {
	case "daily":
		return prefix + "* * *", nil
	case "weekly":
		if len(v.Weekdays) == 0 {
			return "", ErrSchedule
		}
		days := make([]string, len(v.Weekdays))
		for i, name := range v.Weekdays {
			n := slices.Index(weekdays, strings.ToUpper(name))
			if n < 0 {
				return "", ErrSchedule
			}
			days[i] = strconv.Itoa(n)
		}
		slices.Sort(days)
		return prefix + "* * " + strings.Join(days, ","), nil
	case "monthly":
		if len(v.Days) == 0 {
			return "", ErrSchedule
		}
		var days field
		last := false
		for _, day := range v.Days {
			if day == "last" {
				last = true
				continue
			}
			i, err := number(fmt.Sprint(day), 1, 31, nil)
			if err != nil {
				return "", err
			}
			days |= 1 << i
		}
		var fields []string
		for i := 1; i <= 31; i++ {
			if days.has(i) {
				fields = append(fields, strconv.Itoa(i))
			}
		}
		if last {
			fields = append(fields, "L")
		}
		return prefix + strings.Join(fields, ",") + " * *", nil
	}
	return "", ErrSchedule
}
