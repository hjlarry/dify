package generation

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const DirectToolLimit = 24

func (r Request) RouterPrompt() string {
	return "# User instruction\n\n" + strings.TrimSpace(r.Instruction) + "\n\n" + r.idealOutput() + "Return the tool-routing JSON now.\n"
}

func routeQueries(answer Object) ([]string, bool) {
	needs, ok := answer["needs_tools"].(bool)
	list, valid := answer["queries"].([]any)
	if !ok || !valid {
		return nil, false
	}
	if !needs {
		return nil, true
	}
	var queries []string
	for _, raw := range list[:min(len(list), 5)] {
		q := obj(raw)
		name := strings.TrimSpace(text(q["capability"]))
		if name == "" {
			continue
		}
		terms := []string{name}
		words, _ := q["keywords"].([]any)
		for _, v := range words[:min(len(words), 8)] {
			if s := strings.TrimSpace(text(v)); s != "" {
				terms = append(terms, s)
			}
		}
		queries = append(queries, strings.Join(terms, " "))
	}
	return queries, len(queries) > 0
}

func normalizeTerms(value string) string {
	var out strings.Builder
	var prev rune
	for _, ch := range norm.NFKC.String(value) {
		if ch >= 'A' && ch <= 'Z' && (prev >= 'a' && prev <= 'z' || prev >= '0' && prev <= '9') {
			out.WriteByte(' ')
		}
		if unicode.IsLetter(ch) || unicode.IsNumber(ch) {
			out.WriteRune(ch)
		} else {
			out.WriteByte(' ')
		}
		prev = ch
	}
	return cases.Fold().String(strings.Join(strings.Fields(out.String()), " "))
}

func terms(normalized string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(normalized) {
		switch word {
		case "a", "an", "and", "for", "from", "in", "of", "on", "or", "the", "to", "tool", "using", "with":
			continue
		}
		if utf8.RuneCountInString(word) > 1 {
			out[word] = true
		}
	}
	return out
}

func overlap(a, b map[string]bool) float64 {
	var count float64
	for word := range a {
		if b[word] {
			count++
		}
	}
	return count
}

func characters(s string) []string {
	// Split on Unicode code points, not on UTF-8 bytes.
	chars := strings.SplitN(s, "", 161)
	return chars[:min(len(chars), 160)]
}

func ratio(query, name []string) float64 {
	if len(query) == 0 || len(name) == 0 {
		return 0
	}
	return difflib.NewMatcherWithJunk(query, name, false, nil).Ratio()
}

type toolSearch struct {
	title, description, identifier            string
	nameChars, titleChars                     []string
	names, labels, descriptions, capabilities map[string]bool
}

func searchable(t Tool) toolSearch {
	name, label, desc := normalizeTerms(t.Name), normalizeTerms(t.Label), normalizeTerms(t.Description)
	id := normalizeTerms(t.Provider + "/" + t.Name)
	capability := normalizeTerms(t.ProviderLabel + " " + t.ProviderDescription + " " + strings.Join(t.Tags, " "))
	return toolSearch{title: label, description: desc, identifier: id, nameChars: characters(name), titleChars: characters(label), names: terms(id), labels: terms(label), descriptions: terms(desc), capabilities: terms(capability)}
}

// Provider-level metadata is a weak signal. A high fuzzy match can also
// establish confidence when Dify's editor uses different spellings.
func (t toolSearch) score(q string, words map[string]bool, chars []string) (float64, bool) {
	common := overlap(words, t.names)*5 + overlap(words, t.labels)*3 + overlap(words, t.descriptions) + overlap(words, t.capabilities)*0.5
	bonus := 0.0
	if q != "" {
		switch {
		case strings.Contains(t.identifier, q):
			bonus = 8
		case strings.Contains(t.title, q):
			bonus = 6
		case strings.Contains(t.description, q):
			bonus = 2
		}
	}
	fuzzy := max(ratio(chars, t.nameChars), ratio(chars, t.titleChars))
	return common + bonus + fuzzy, common != 0 || fuzzy >= 0.72
}

type rankedTool struct {
	tool  Tool
	score float64
}

func routeMatches(tools []Tool, queries []string) ([]rankedTool, bool) {
	if len(queries) == 0 {
		return nil, true
	}
	matches := map[toolKey]rankedTool{}
	search := make([]toolSearch, len(tools))
	for i, t := range tools {
		search[i] = searchable(t)
	}
	for _, query := range queries {
		q := normalizeTerms(query)
		words, chars := terms(q), characters(q)
		var ranked []rankedTool
		for i, v := range search {
			if score, ok := v.score(q, words, chars); ok {
				ranked = append(ranked, rankedTool{tools[i], score})
			}
		}
		if len(ranked) == 0 {
			return nil, false
		}
		// The incoming catalogue is stable-sorted by provider and action.
		slices.SortStableFunc(ranked, func(a, b rankedTool) int { return cmp.Compare(b.score, a.score) })
		for _, r := range ranked[:min(3, len(ranked))] {
			k := key(r.tool)
			if r.score > matches[k].score {
				matches[k] = r
			}
		}
	}
	out := make([]rankedTool, 0, len(matches))
	for _, v := range matches {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b rankedTool) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.tool.Provider, b.tool.Provider), cmp.Compare(a.tool.Name, b.tool.Name), cmp.Compare(a.tool.Kind, b.tool.Kind))
	})
	return out, true
}

// PromptTools always preserves explicit identifiers and existing graph
// references. A malformed router reply or unmatched capability triggers
// the 80-action fallback, with all pinned actions first.
func (r Request) PromptTools(tools []Tool, answer Object) []Tool {
	if len(tools) <= DirectToolLimit {
		return tools
	}
	pinned := r.pinned(tools)
	var out []Tool
	for _, t := range tools {
		if pinned[key(t)] {
			out = append(out, t)
		}
	}
	queries, valid := routeQueries(answer)
	ranked, matched := routeMatches(tools, queries)
	if !valid || !matched {
		for _, t := range tools {
			if len(out) >= 80 {
				break
			}
			if !pinned[key(t)] {
				out = append(out, t)
			}
		}
		return out
	}
	counts := map[string]int{}
	for _, r := range ranked {
		t := r.tool
		if pinned[key(t)] || counts[t.Provider] >= 4 {
			continue
		}
		counts[t.Provider]++
		out = append(out, t)
	}
	return out
}

// SearchInstalled scores individual actions without provider-level tags.
// Canvas discovery also accepts a substring match on the provider name.
func SearchInstalled(tools []Tool, query string) []string {
	fold := cases.Fold()
	needle := fold.String(query)
	q := normalizeTerms(fmt.Sprintf("%.100s", query))
	words, chars := terms(q), characters(q)
	var matches []rankedTool
	for _, tool := range tools {
		candidate := searchable(Tool{Provider: tool.Provider, Name: tool.Name, Label: tool.Label, Description: tool.Description})
		score, confident := candidate.score(q, words, chars)
		if confident || strings.Contains(fold.String(tool.Provider), needle) {
			matches = append(matches, rankedTool{tool, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b rankedTool) int { return cmp.Compare(b.score, a.score) })
	result := []string{}
	for _, r := range matches[:min(5, len(matches))] {
		var b strings.Builder
		writeTool(&b, r.tool)
		if r.tool.NeedsCredentials {
			b.WriteString("\nCredentials: required (ensure provider is authorized in workspace)")
		} else {
			b.WriteString("\nCredentials: none required")
		}
		result = append(result, fmt.Sprintf("%.3500s", b.String()))
	}
	return result
}

// FindInstalled rejects ambiguous identities across provider namespaces.
func FindInstalled(tools []Tool, provider, name string) *Tool {
	t, _ := (toolKey{provider: strings.TrimSpace(provider), name: strings.TrimSpace(name)}).lookup(tools)
	return t
}
