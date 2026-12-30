package usecase

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

const providerSelection = "__knowledgeFsProviderSelection"

// Check the configured provider before looking at the selected content.
// Website URLs form a multiset. Connector item identities form a set.
func changesSource(current, edit, selection domain.Object) (bool, error) {
	meta, _ := current["metadata"].(domain.Object)
	kind := productText(selection, "kind")
	provider, ok := meta["providerKind"].(string)
	if ok {
		if (provider == "online-document" || provider == "online-drive") && strings.ReplaceAll(kind, "_", "-") != provider {
			return false, domain.ErrSourceKind
		}
	} else if current["type"] == "web" && kind != "website_crawl" {
		return false, domain.ErrSourceKind
	}
	if current["status"] == "error" || edit["uri"] != nil && edit["uri"] != current["uri"] {
		return true, nil
	}
	if params := edit["providerParameters"]; params != nil && !sourceEqual(params, meta["parameters"]) {
		return true, nil
	}
	changes, _ := edit["metadata"].(domain.Object)
	for key, value := range changes {
		if key != "syncPolicy" && !sourceEqual(value, meta[key]) {
			return true, nil
		}
	}
	if kind == "website_crawl" {
		urls, _ := selection["sourceUrls"].([]any)
		want, _ := urlCounts(urls)
		return !maps.Equal(want, previousURLs(meta)), nil
	}
	saved, _ := meta[providerSelection].(domain.Object)
	hashes, _ := saved["identityHashes"].([]any)
	old := map[string]bool{}
	for _, v := range hashes {
		h, ok := v.(string)
		if !ok {
			return true, nil
		}
		old[h] = true
	}
	selected := map[string]bool{}
	items, _ := selection["items"].([]any)
	for _, v := range items {
		item, _ := v.(domain.Object)
		h := sha256.Sum256([]byte(strings.ReplaceAll(kind, "_", "-") + "\x00" + productText(item, "providerItemId")))
		selected[hex.EncodeToString(h[:])] = true
	}
	return !maps.Equal(old, selected), nil
}

func urlCounts(value any) (map[string]int, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	counts := map[string]int{}
	for _, v := range items {
		u, ok := v.(string)
		if !ok {
			return nil, false
		}
		counts[canonicalSourceURL(u)]++
	}
	return counts, true
}

func previousURLs(meta domain.Object) map[string]int {
	selection, _ := meta["__knowledgeFsWebsiteSelection"].(domain.Object)
	if version, _ := domain.SpaceRevisionValue(selection["version"]); version == 1 {
		if urls, ok := urlCounts(selection["sourceUrls"]); ok {
			return urls
		}
	}
	preview, _ := meta["initialPreview"].(domain.Object)
	value := preview["canonicalSourceUrls"]
	if items, _ := value.([]any); len(items) == 0 {
		value = preview["requestedSourceUrls"]
	}
	if urls, ok := urlCounts(value); ok {
		return urls
	}
	crawled, _ := meta["crawled"].(domain.Object)
	counts := map[string]int{}
	for source := range crawled {
		counts[canonicalSourceURL(source)]++
	}
	return counts
}

// Match Python container equality. When either operand is numeric, bool
// compares as 0/1 and a JSON decimal compares as its decoded binary float.
// Keep integer values exact even when they cannot be represented by float64.
func sourceEqual(a, b any) bool {
	switch x := a.(type) {
	case domain.Object:
		y, ok := b.(domain.Object)
		return ok && maps.EqualFunc(x, y, sourceEqual)
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, sourceEqual)
	case string, nil:
		return a == b
	}
	x, y := sourceNumber(a), sourceNumber(b)
	return x != nil && y != nil && x.Cmp(y) == 0
}

func sourceNumber(v any) *big.Rat {
	n := new(big.Rat)
	switch x := v.(type) {
	case bool:
		if x {
			return n.SetInt64(1)
		}
		return n
	case int:
		return n.SetInt64(int64(x))
	case int64:
		return n.SetInt64(x)
	case float64:
		return n.SetFloat64(x)
	case json.Number:
		if !strings.ContainsAny(x.String(), ".eE") {
			i, ok := new(big.Int).SetString(x.String(), 10)
			if ok {
				return n.SetInt(i)
			}
		} else if f, err := strconv.ParseFloat(x.String(), 64); err == nil {
			return n.SetFloat64(f)
		}
	}
	return nil
}
