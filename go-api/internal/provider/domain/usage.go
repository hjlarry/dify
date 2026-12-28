package domain

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// The Plugin Daemon sends Decimal prices as strings or JSON numbers. Keep
// their exact decimal value during aggregation, then let PostgreSQL apply the
// scale of each existing message column.
type Price string

func (p *Price) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	s := strings.Trim(string(b), `"`)
	if len(s) > 48 || s == "" {
		return ErrProtocol
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n >= 999999.99995 {
		return ErrProtocol
	}
	if n == 0 {
		*p = "0.0"
		return nil
	}
	if strings.ContainsAny(s, "eE") {
		s = strconv.FormatFloat(n, 'f', -1, 64)
	}
	if strings.ContainsAny(s, "_xX") {
		return ErrProtocol
	}
	*p = Price(s)
	return nil
}
func (p Price) plus(b Price) Price {
	if p == "" || p == "0.0" {
		return b
	}
	if b == "" || b == "0.0" {
		return p
	}
	x, ok := new(big.Rat).SetString(string(p))
	y, valid := new(big.Rat).SetString(string(b))
	if !ok || !valid {
		return "0.0"
	}
	n := x.Add(x, y)
	scale, _ := n.FloatPrec()
	return Price(n.FloatString(max(1, scale)))
}

type Usage struct {
	Prompt              int64    `json:"prompt_tokens"`
	PromptUnitPrice     Price    `json:"prompt_unit_price"`
	PromptPriceUnit     Price    `json:"prompt_price_unit"`
	PromptPrice         Price    `json:"prompt_price"`
	Completion          int64    `json:"completion_tokens"`
	CompletionUnitPrice Price    `json:"completion_unit_price"`
	CompletionPriceUnit Price    `json:"completion_price_unit"`
	CompletionPrice     Price    `json:"completion_price"`
	Total               int64    `json:"total_tokens"`
	TotalPrice          Price    `json:"total_price"`
	Currency            string   `json:"currency"`
	Latency             float64  `json:"latency"`
	First               *float64 `json:"time_to_first_token"`
	Generate            *float64 `json:"time_to_generate"`
}

func EmptyUsage() Usage {
	return Usage{Currency: "USD", PromptUnitPrice: "0.0", PromptPriceUnit: "0.0", PromptPrice: "0.0", CompletionUnitPrice: "0.0", CompletionPriceUnit: "0.0", CompletionPrice: "0.0", TotalPrice: "0.0"}
}

func ReadUsage(b []byte) (Usage, error) {
	u := EmptyUsage()
	if err := json.Unmarshal(b, &u); err != nil || u.Prompt < 0 || u.Completion < 0 || u.Total < 0 || u.Prompt > math.MaxInt32 || u.Completion > math.MaxInt32 || u.Total > math.MaxInt32 || u.Latency < 0 || len(u.Currency) > 255 || strings.ContainsRune(u.Currency, 0) {
		return EmptyUsage(), ErrProtocol
	}
	if u.Total == 0 {
		u.Total = u.Prompt + u.Completion
	}
	return u, nil
}

// Graphon adds amounts and counters but uses the last model's unit prices.
func (u Usage) Plus(v Usage) Usage {
	if u.Total == 0 {
		return v
	}
	v.Prompt += u.Prompt
	v.Completion += u.Completion
	v.Total += u.Total
	v.PromptPrice = u.PromptPrice.plus(v.PromptPrice)
	v.CompletionPrice = u.CompletionPrice.plus(v.CompletionPrice)
	v.TotalPrice = u.TotalPrice.plus(v.TotalPrice)
	v.Latency += u.Latency
	return v
}
