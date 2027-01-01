package domain

import (
	"math/big"
)

type CallLogUsage struct {
	ID, Execution, Status, ChildAgent string
	Reported, External                bool
	Total                             int64
	Cost, Currency                    string
}

type CallUsageSummary struct {
	Reported    int               `json:"reported_executions"`
	Unknown     int               `json:"unknown_executions"`
	Unconfirmed int               `json:"unconfirmed_calls"`
	Tokens      *int64            `json:"native_tokens"`
	External    *int64            `json:"external_reported_tokens"`
	Costs       map[string]string `json:"native_cost_by_currency"`
}

// An execution may be observed before its final usage arrives. Prefer the
// bound fact for that execution over an earlier unknown observation.
func SummarizeCalls(calls map[string]CallLogUsage) CallUsageSummary {
	summary := CallUsageSummary{Costs: map[string]string{}}
	executions := make(map[string]CallLogUsage)
	for _, c := range calls {
		if c.Execution == "" {
			if c.Status == "outcome_unknown" || c.Status == "stop_unconfirmed" {
				summary.Unconfirmed++
			}
			continue
		}
		if !executions[c.Execution].Reported {
			executions[c.Execution] = c
		}
	}
	prices := map[string]*big.Rat{}
	var tokens, external int64
	for _, fact := range executions {
		if !fact.Reported {
			summary.Unknown++
			continue
		}
		summary.Reported++
		if fact.External {
			external += fact.Total
			summary.External = &external
			continue
		}
		tokens += fact.Total
		summary.Tokens = &tokens
		if fact.Currency != "" && fact.Cost != "" {
			price, ok := new(big.Rat).SetString(fact.Cost)
			if !ok {
				continue
			}
			if prices[fact.Currency] == nil {
				prices[fact.Currency] = new(big.Rat)
			}
			prices[fact.Currency].Add(prices[fact.Currency], price)
		}
	}
	for currency, price := range prices {
		summary.Costs[currency] = price.FloatString(18)
	}
	return summary
}
