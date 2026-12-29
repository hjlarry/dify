// Package domain implements the date and trigger rules shared by publication
// and delivery. All persisted schedule instants are UTC.
package domain

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

var ErrSchedule = errors.New("invalid workflow trigger schedule")

type field uint64

func (f field) has(i int) bool { return f&(1<<i) != 0 }

var months = []string{"", "JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}
var weekdays = []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}

func number(s string, lo, hi int, names []string) (int, error) {
	if s != "" {
		for i, name := range names {
			if name == s {
				return i, nil
			}
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi || strings.HasPrefix(s, "+") {
		return 0, ErrSchedule
	}
	return n, nil
}

// A step continues through a wrapping range, e.g. FRI-MON/2 or 22-3/2.
func span(s string, lo, hi int, names []string) (field, error) {
	part, stride, stepped := strings.Cut(s, "/")
	step := 1
	if stepped {
		n, err := number(stride, 1, 1<<31-1, nil)
		if err != nil {
			return 0, err
		}
		step = n
	}
	start, end := lo, hi
	if part != "*" {
		first, last, ranged := strings.Cut(part, "-")
		parse := func(token string) (int, error) {
			if hi == 6 && token == "7" {
				return 0, nil
			}
			return number(token, lo, hi, names)
		}
		var err error
		if start, err = parse(first); err != nil {
			return 0, err
		}
		if ranged {
			if end, err = parse(last); err != nil {
				return 0, err
			}
			if end < start || hi == 6 && end == 0 && last == "7" && start == 0 {
				end += hi - lo + 1
			}
		} else if !stepped {
			end = start
		}
	}
	var bits field
	for i := start; i <= end; i += step {
		bits |= 1 << ((i-lo)%(hi-lo+1) + lo)
	}
	return bits, nil
}

type calendar struct {
	minute, hour, day, month, week field
	everyDay, everyWeekday, last   bool
	nearest                        int
	// Index zero is the last occurrence of a weekday. Index 1..5 is its
	// occurrence from the start of the month.
	nth [6]field
}

func parseCron(expr string) (calendar, error) {
	var c calendar
	s := strings.ToUpper(strings.TrimSpace(expr))
	switch s {
	case "@HOURLY":
		s = "0 * * * *"
	case "@DAILY", "@MIDNIGHT":
		s = "0 0 * * *"
	case "@WEEKLY":
		s = "0 0 * * 0"
	case "@MONTHLY":
		s = "0 0 1 * *"
	case "@YEARLY", "@ANNUALLY":
		s = "0 0 1 1 *"
	}
	parts := strings.Fields(s)
	if len(parts) != 5 || len(expr) > 255 {
		return c, ErrSchedule
	}
	for _, i := range []int{2, 4} {
		if parts[i] == "?" {
			parts[i] = "*"
		}
	}
	c.everyDay, c.everyWeekday = parts[2] == "*", parts[4] == "*"
	fields := []struct {
		target *field
		lo, hi int
		names  []string
	}{
		{&c.minute, 0, 59, nil}, {&c.hour, 0, 23, nil}, {&c.day, 1, 31, nil}, {&c.month, 1, 12, months}, {&c.week, 0, 6, weekdays},
	}
	for i, f := range fields {
		for _, piece := range strings.Split(parts[i], ",") {
			target := f.target
			switch {
			case i == 2 && piece == "L":
				c.last = true
				continue
			case i == 2 && strings.HasSuffix(piece, "W"):
				n, err := number(strings.TrimSuffix(piece, "W"), 1, 31, nil)
				if err != nil || parts[i] != piece {
					return c, ErrSchedule
				}
				c.nearest = n
				continue
			case i == 4 && strings.HasPrefix(piece, "L"):
				piece = piece[1:]
				target = &c.nth[0]
			case i == 4 && strings.Contains(piece, "#"):
				name, which, _ := strings.Cut(piece, "#")
				n, err := number(which, 1, 5, nil)
				if err != nil {
					return c, ErrSchedule
				}
				target = &c.nth[n]
				piece = name
			}
			b, err := span(piece, f.lo, f.hi, f.names)
			if err != nil {
				return c, err
			}
			*target |= b
		}
	}
	if c.nth != [6]field{} && c.week != 0 {
		return c, ErrSchedule
	}
	return c, nil
}

func (c calendar) date(t time.Time) bool {
	y, m, d := t.Date()
	if !c.month.has(int(m)) {
		return false
	}
	weekday := int(t.Weekday())
	last := time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := c.day.has(d) || c.last && d == last
	if c.nearest > 0 {
		n := min(c.nearest, last)
		switch time.Date(y, m, n, 0, 0, 0, 0, time.UTC).Weekday() {
		case time.Saturday:
			if n == 1 {
				n += 2
			} else {
				n--
			}
		case time.Sunday:
			if n == last {
				n -= 2
			} else {
				n++
			}
		}
		day = d == n
	}
	week := c.week.has(weekday) || c.nth[(d-1)/7+1].has(weekday) || d+7 > last && c.nth[0].has(weekday)
	if c.everyDay || c.everyWeekday {
		return day && week
	}
	return day || week
}

func (c calendar) matches(t time.Time) bool {
	return c.minute.has(t.Minute()) && c.hour.has(t.Hour()) && c.date(t)
}

// Next returns the first occurrence strictly after base. Walk real instants
// so a repeated wall-clock minute can be delivered twice. A nonexistent
// fixed-hour invocation fires at the first valid instant after the gap,
// while an hourly pattern advances to the next matching real minute,
// matching croniter with zoneinfo in the 1.21.1 runtime.
func Next(expr, zone string, base time.Time) (time.Time, error) {
	c, err := parseCron(expr)
	if err != nil || zone == "" || zone == "Local" {
		return time.Time{}, ErrSchedule
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.Time{}, ErrSchedule
	}
	t := base.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(50, 0, 0)
	_, offset := base.In(loc).Zone()
	for t.Before(limit) {
		local := t.In(loc)
		_, current := local.Zone()
		if current > offset && c.hour != 1<<24-1 {
			for n := current - offset; n > 0; n -= 60 {
				if c.matches(t.Add(time.Duration(current-n) * time.Second)) {
					return t, nil
				}
			}
		}
		offset = current
		if c.matches(local) {
			return t, nil
		}
		// Skip empty dates and hours but do not jump over a zone transition.
		advance := 1
		if !c.date(local) {
			advance = (24-local.Hour())*60 - local.Minute()
		} else if !c.hour.has(local.Hour()) {
			advance = 60 - local.Minute()
		}
		next := t.Add(time.Duration(advance) * time.Minute)
		if _, bound := local.ZoneBounds(); bound.After(t) && next.After(bound) {
			next = bound.UTC()
		}
		t = next
	}
	return time.Time{}, ErrSchedule
}
