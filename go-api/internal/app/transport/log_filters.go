package transport

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// Console query arrays can be repeated, indexed, or use the singular
// legacy alias. Index order matters when a log matches several sources.
func logValues(q url.Values, keys ...string) []string {
	var result []string
	for _, key := range keys {
		values := slices.Clone(q[key])
		type entry struct {
			index int
			key   string
		}
		var indexed []entry
		for name := range q {
			raw, ok := strings.CutPrefix(name, key+"[")
			if !ok || !strings.HasSuffix(raw, "]") {
				continue
			}
			digits := strings.TrimSuffix(raw, "]")
			if strings.Trim(digits, "0123456789") != "" {
				continue
			}
			if n, err := strconv.Atoi(digits); err == nil {
				indexed = append(indexed, entry{n, name})
			}
		}
		slices.SortFunc(indexed, func(a, b entry) int { return cmp.Or(cmp.Compare(a.index, b.index), cmp.Compare(a.key, b.key)) })
		for _, item := range indexed {
			values = append(values, q[item.key]...)
		}
		for _, raw := range values {
			if v := strings.TrimSpace(raw); v != "" {
				result = append(result, v)
			}
		}
	}
	return result
}

func logQuery(q url.Values, list bool) (domain.LogQuery, error) {
	var f domain.LogQuery
	page, err := integer(q.Get("page"), 1, 1<<31-1)
	limit, e := integer(q.Get("limit"), 20, 100)
	if err != nil || e != nil || q.Has("page") && q.Get("page") == "" || q.Has("limit") && q.Get("limit") == "" {
		return f, domain.ErrInvalid
	}
	field, order := strings.ToLower(strings.TrimSpace(q.Get("sort_by"))), strings.ToLower(strings.TrimSpace(q.Get("sort_order")))
	if q.Has("sort_by") && field != "created_at" && field != "updated_at" || q.Has("sort_order") && order != "asc" && order != "desc" {
		return f, domain.ErrInvalid
	}
	f = domain.LogQuery{Page: page, Limit: limit, Created: field == "created_at", Ascending: order == "asc", Keyword: q.Get("keyword"), Start: q.Get("start"), End: q.Get("end"),
		Sources: logValues(q, "sources", "source"), Statuses: logValues(q, "statuses", "status")}
	if list {
		f.Users, f.Accounts = logValues(q, "end_user_ids"), logValues(q, "account_ids")
		for _, ids := range [][]string{f.Users, f.Accounts} {
			if len(ids) > 100 {
				return f, domain.ErrInvalid
			}
			for i, id := range ids {
				parsed, err := uuid.Parse(id)
				if err != nil {
					return f, domain.ErrInvalid
				}
				ids[i] = parsed.String()
			}
		}
	}
	return f, nil
}
