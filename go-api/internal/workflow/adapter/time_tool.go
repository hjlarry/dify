package adapter

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func toolZone(name string) (*time.Location, error) {
	if name == "" {
		return time.Local, nil
	}
	zone, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return nil, fmt.Errorf("Invalid timezone: '%s'", name)
	}
	return zone, nil
}

// localizeClock follows the reference's fold=0/1 rule. A repeated wall time
// selects its later occurrence. A missing wall time advances by the offset
// change, which can be half an hour or even a whole day.
func localizeClock(value string, zone *time.Location) (time.Time, error) {
	wall, err := time.Parse("2006-1-2 15:4:5", value)
	if err != nil || wall.Year() < 1 || strings.ContainsAny(value, ".,") {
		return time.Time{}, fmt.Errorf("time data '%s' does not match format '%%Y-%%m-%%d %%H:%%M:%%S'", value)
	}
	instant := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, zone)
	start, end := instant.ZoneBounds()
	for _, edge := range []time.Time{start, end} {
		if edge.IsZero() {
			continue
		}
		_, before := edge.Add(-time.Second).In(zone).Zone()
		_, after := edge.In(zone).Zone()
		first, last := edge.Unix()+int64(min(before, after)), edge.Unix()+int64(max(before, after))
		if wall.Unix() >= first && wall.Unix() < last {
			return time.Unix(wall.Unix()-int64(min(before, after)), 0).In(zone), nil
		}
	}
	return instant, nil
}

func timeTool(name string, args engine.Fields, now time.Time) (string, error) {
	text := func(k, fallback string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return fallback
	}
	switch name {
	case "current_time":
		tz := text("timezone", "UTC")
		zone, err := toolZone(tz)
		if err != nil || tz == "" {
			return "Invalid timezone: " + tz, nil
		}
		format := text("format", "")
		if format == "" {
			format = "%Y-%m-%d %H:%M:%S %Z"
		}
		return strftime(now.In(zone), format), nil
	case "weekday":
		number := func(key string) int {
			v, err := strconv.ParseFloat(fmt.Sprint(args[key]), 64)
			if err != nil || v < 1 || v > 9999 {
				return 0
			}
			return int(v)
		}
		y, m, d := number("year"), number("month"), number("day")
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if y == 0 || t.Year() != y || int(t.Month()) != m || t.Day() != d {
			return fmt.Sprintf("Invalid date: Year %v, Month %v, Day %v.", args["year"], args["month"], args["day"]), nil
		}
		return fmt.Sprintf("%s %d, %d is %s.", t.Month(), d, y, t.Weekday()), nil
	case "timezone_conversion":
		source, target := text("current_timezone", "Asia/Shanghai"), text("target_timezone", "Asia/Tokyo")
		from, err := toolZone(source)
		if err != nil {
			return "", err
		}
		to, err := toolZone(target)
		if err != nil {
			return "", err
		}
		t, err := localizeClock(text("current_time", ""), from)
		if err != nil {
			return "", err
		}
		return t.In(to).Format(time.DateTime), nil
	case "localtime_to_timestamp":
		loc, err := toolZone(text("timezone", "Asia/Shanghai"))
		if err != nil {
			return "", err
		}
		t, err := localizeClock(text("localtime", ""), loc)
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(t.Unix(), 10), nil
	case "timestamp_to_localtime":
		loc, err := toolZone(text("timezone", "Asia/Shanghai"))
		if err != nil {
			return "", err
		}
		ts, err := strconv.ParseFloat(fmt.Sprint(args["timestamp"]), 64)
		if err != nil || math.IsNaN(ts) || ts < -62135683200 || ts > 253402387200 {
			return "", errors.New("Invalid timestamp")
		}
		seconds, fraction := math.Modf(ts)
		t := time.Unix(int64(seconds), int64(math.RoundToEven(fraction*1e6))*1000).In(loc)
		if t.Year() < 1 || t.Year() > 9999 {
			return "", errors.New("Invalid timestamp")
		}
		return t.Format(time.DateTime), nil
	}
	return "", errors.New("Unknown time tool")
}

var timeLayouts = map[byte]string{
	'%': "%", 'a': "Mon", 'A': "Monday", 'b': "Jan", 'h': "Jan", 'B': "January", 'c': time.ANSIC,
	'd': "02", 'D': "01/02/06", 'x': "01/02/06", 'e': "_2", 'F': time.DateOnly,
	'H': "15", 'I': "03", 'j': "002", 'm': "01", 'M': "04", 'n': "\n", 'p': "PM", 'P': "pm",
	'r': "03:04:05 PM", 'R': "15:04", 'S': "05", 't': "\t", 'T': time.TimeOnly, 'X': time.TimeOnly,
	'y': "06", 'Y': "2006",
}

// strftime interprets the format supplied to current_time. Literal digits
// and text between directives must never be interpreted as Go layouts.
func strftime(t time.Time, format string) string {
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 == len(format) {
			b.WriteByte(format[i])
			continue
		}
		start := i
		i++
		flag := byte(0)
		if i+1 < len(format) && strings.ContainsRune("-_0^:", rune(format[i])) {
			flag = format[i]
			i++
		}
		var value string
		switch format[i] {
		case 'C':
			value = fmt.Sprintf("%02d", t.Year()/100)
		case 'f':
			value = fmt.Sprintf("%06d", t.Nanosecond()/1000)
		case 'G', 'g', 'V':
			year, week := t.ISOWeek()
			if format[i] == 'G' {
				value = strconv.Itoa(year)
			} else if format[i] == 'g' {
				value = fmt.Sprintf("%02d", year%100)
			} else {
				value = fmt.Sprintf("%02d", week)
			}
		case 's':
			value = strconv.FormatInt(t.Unix(), 10)
		case 'u':
			value = strconv.Itoa((int(t.Weekday())+6)%7 + 1)
		case 'U', 'W':
			day := int(t.Weekday())
			if format[i] == 'W' {
				day = (day + 6) % 7
			}
			value = fmt.Sprintf("%02d", (t.YearDay()+6-day)/7)
		case 'w':
			value = strconv.Itoa(int(t.Weekday()))
		case 'z':
			if flag == ':' {
				value = t.Format("-07:00")
			} else {
				value = t.Format("-0700")
			}
		case 'Z':
			value, _ = t.Zone()
		default:
			if layout, ok := timeLayouts[format[i]]; ok {
				value = t.Format(layout)
			} else {
				value = format[start : i+1]
			}
		}
		switch flag {
		case '-', '_', '0':
			n := 0
			for n+1 < len(value) && (value[n] == '0' || value[n] == ' ') {
				n++
			}
			if flag == '-' {
				value = value[n:]
			} else if flag == '_' {
				value = strings.Repeat(" ", n) + value[n:]
			} else {
				value = strings.Repeat("0", n) + value[n:]
			}
		case '^':
			value = strings.ToUpper(value)
		}
		b.WriteString(value)
	}
	return b.String()
}
