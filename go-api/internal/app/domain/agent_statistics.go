package domain

import (
	"cmp"
	"strconv"
	"strings"
)

type AgentStatisticDay struct {
	Day, Price                                        string
	Messages, Sessions, Users, Tokens, Answers, Likes int64
	Latency                                           float64
}

// Workflow node costs are NUMERIC(65,30). The reference adds them with a
// 28-digit Decimal context, retaining trailing zeroes up to that precision.
// Keep decimal digits throughout, including for scientific notation.
func agentCost(raw string) string {
	sign := ""
	if strings.HasPrefix(raw, "-") {
		sign = "-"
		raw = raw[1:]
	}
	integer, fraction, _ := strings.Cut(raw, ".")
	digits := strings.TrimLeft(integer+fraction, "0")
	if digits == "" {
		return "0"
	}
	exponent := len(digits) - len(fraction) - 1
	const precision = 28
	if len(digits) > precision {
		rest := digits[precision:]
		buf := []byte(digits[:precision])
		if rest[0] > '5' || rest[0] == '5' && (buf[precision-1]%2 == 1 || strings.Trim(rest[1:], "0") != "") {
			i := precision - 1
			for i >= 0 && buf[i] == '9' {
				buf[i] = '0'
				i--
			}
			if i < 0 {
				buf[0] = '1'
				exponent++
			} else {
				buf[i]++
			}
		}
		digits = string(buf)
	}
	if exponent < -6 || exponent >= len(digits) {
		if len(digits) > 1 {
			digits = digits[:1] + "." + digits[1:]
		}
		positive := ""
		if exponent >= 0 {
			positive = "+"
		}
		return sign + digits + "E" + positive + strconv.Itoa(exponent)
	}
	if exponent < 0 {
		return sign + "0." + strings.Repeat("0", -exponent-1) + digits
	}
	if exponent+1 < len(digits) {
		digits = digits[:exponent+1] + "." + digits[exponent+1:]
	}
	return sign + digits
}

func (d AgentStatisticDay) Metrics() View {
	ratio := func(a, b float64, places int) float64 {
		if b == 0 {
			return 0
		}
		return Rounded(a/b, places)
	}
	return View{
		"total_messages": d.Messages, "total_conversations": d.Sessions, "total_end_users": d.Users,
		"total_tokens": d.Tokens, "total_price": agentCost(d.Price), "currency": "USD",
		"average_session_interactions": ratio(float64(d.Messages), float64(d.Sessions), 2),
		"average_response_time":        ratio(d.Latency*1000, float64(d.Messages), 4),
		"tokens_per_second":            ratio(float64(d.Answers), d.Latency, 4),
		"user_satisfaction_rate":       ratio(float64(d.Likes)*100, float64(d.Messages), 2),
	}
}

func AgentStatistics(source string, days []AgentStatisticDay) View {
	charts := map[string][]View{}
	fields := map[string][2]string{
		"daily_messages":               {"message_count", "total_messages"},
		"daily_conversations":          {"conversation_count", "total_conversations"},
		"daily_end_users":              {"terminal_count", "total_end_users"},
		"token_usage":                  {"token_count", "total_tokens"},
		"average_session_interactions": {"interactions", "average_session_interactions"},
		"average_response_time":        {"latency", "average_response_time"},
		"tokens_per_second":            {"tps", "tokens_per_second"},
		"user_satisfaction_rate":       {"rate", "user_satisfaction_rate"},
	}
	for key := range fields {
		charts[key] = []View{}
	}
	summary := AgentStatisticDay{}.Metrics()
	for _, d := range days {
		metrics := d.Metrics()
		if d.Day == "" {
			summary = metrics
			continue
		}
		for key, field := range fields {
			point := View{"date": d.Day, field[0]: metrics[field[1]]}
			if key == "token_usage" {
				point["total_price"], point["currency"] = metrics["total_price"], "USD"
			}
			charts[key] = append(charts[key], point)
		}
	}
	return View{"source": cmp.Or(source, "all"), "summary": summary, "charts": charts}
}
