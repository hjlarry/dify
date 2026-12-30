package domain

import (
	"strings"
	"testing"
)

func TestActionResponses(t *testing.T) {
	body := func(shape any) Object { return Object{"content": Object{"application/json": Object{"schema": shape}}} }
	valid := body(Object{"type": "object"})
	nested := Object{}
	for range 13 {
		nested = Object{"items": nested}
	}
	for _, c := range []struct {
		responses Object
		state     string
	}{
		{nil, "absent"},
		{Object{"400": valid, "200": Object{"content": Object{"text/plain": valid}}}, "absent"},
		{Object{"2XX": valid, "400": valid}, "declared"},
		{Object{"200": valid, "201": valid}, "ambiguous"},
		{Object{"202": body(Object{"properties": Object{"a": Object{"$ref": "#/schema"}}})}, "unsupported"},
		{Object{"202": body(false)}, "unsupported"},
		{Object{"202": body(nested)}, "oversized"},
		{Object{"202": body(Object{"x": make([]any, 511)})}, "oversized"},
		{Object{"202": body(Object{"x": strings.Repeat("字", 2730)})}, "oversized"},
		{Object{"202": body(Object{"x": strings.Repeat("a", 8184)})}, "declared"},
	} {
		got := ActionResponses(Object{"responses": c.responses})
		if got.State != c.state || got.Schemas == nil || (got.State == "declared") != (len(got.Schemas) == 1) {
			t.Errorf("expected %s, got %s (%d schemas)", c.state, got.State, len(got.Schemas))
		}
	}
}
