package keyword

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	blocks    = regexp.MustCompile(`[一-鿕A-Za-z0-9+#&._%\-]+`)
	fragments = regexp.MustCompile(`[一-鿕]+|[A-Za-z0-9]+(?:\.[0-9]+)?%?|[^一-鿕A-Za-z0-9]+`)
	parts     = regexp.MustCompile(`[\p{L}\p{N}_]+`)
)

// Find the maximum log probability path over dictionary edges. Unknown
// runs of single characters are segmented with the four-state model.
func (l *lexicon) segment(block string, emit, unknown func(string)) {
	offsets := make([]int, 0, len(block)+1)
	for i := range block {
		offsets = append(offsets, i)
	}
	n := len(offsets)
	offsets = append(offsets, len(block))
	scores := make([]float64, n+1)
	next := make([]int, n)
	for i := n - 1; i >= 0; i-- {
		start := offsets[i]
		c, _ := utf8.DecodeRuneInString(block[start:])
		end := start + l.widths[c]
		best := math.Inf(-1)
		for j := i + 1; j <= n && offsets[j] <= end; j++ {
			if w, ok := l.words[block[start:offsets[j]]]; ok && w+scores[j] >= best {
				best, next[i] = w+scores[j], j
			}
		}
		if next[i] == 0 {
			best, next[i] = scores[i+1]-l.totalLog, i+1
		}
		scores[i] = best
	}
	flush := func(i, j int) {
		if j == i {
			return
		}
		text := block[offsets[i]:offsets[j]]
		if _, known := l.words[text]; j-i == 1 || known {
			for _, r := range text {
				emit(string(r))
			}
			return
		}
		unknown(text)
	}
	pending := 0
	for i := 0; i < n; i = next[i] {
		if next[i] > i+1 {
			flush(pending, i)
			emit(block[offsets[i]:offsets[next[i]]])
			pending = next[i]
		}
	}
	flush(pending, n)
}

func (l *lexicon) cut(block string, emit func(string)) {
	l.segment(block, emit, func(text string) {
		for _, part := range fragments.FindAllString(text, -1) {
			c, _ := utf8.DecodeRuneInString(part)
			if c >= '一' && c <= '鿕' {
				l.splitHan([]rune(part), emit)
			} else {
				emit(part)
			}
		}
	})
}

// The model's state order is B, E, M, S. On equal costs Jieba takes
// the lexicographically larger state, including for the final E/S choice.
func (l *lexicon) splitHan(text []rune, emit func(string)) {
	const unlikely = -3.14e100
	if len(text) < 2 {
		if len(text) == 1 {
			emit(string(text))
		}
		return
	}
	prev := [4][2]byte{{1, 3}, {0, 2}, {0, 2}, {1, 3}}
	trace := make([][4]byte, len(text))
	score := l.initial
	for i, ch := range text {
		var updated [4]float64
		for state, from := range prev {
			prob, ok := l.emission[state][ch]
			if !ok {
				prob = unlikely
			}
			if i == 0 {
				updated[state] = score[state] + prob
				continue
			}
			a, b := from[0], from[1]
			left, right := score[a]+l.transition[a][state]+prob, score[b]+l.transition[b][state]+prob
			if left > right {
				updated[state], trace[i][state] = left, a
			} else {
				updated[state], trace[i][state] = right, b
			}
		}
		score = updated
	}
	state := byte(3)
	if score[1] > score[3] {
		state = 1
	}
	states := make([]byte, len(text))
	for i := len(text) - 1; i >= 0; i-- {
		states[i] = state
		state = trace[i][state]
	}
	start := 0
	for i, s := range states {
		if s == 1 || s == 3 {
			emit(string(text[start : i+1]))
			start = i + 1
		}
	}
}

func Extract(text string, limit int) ([]string, error) {
	l, err := load()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	freq := map[string]float64{}
	var order []string
	emit := func(w string) {
		if utf8.RuneCountInString(w) < 2 || l.stops[strings.ToLower(w)] {
			return
		}
		if freq[w] == 0 {
			order = append(order, w)
		}
		freq[w]++
	}
	for _, block := range blocks.FindAllString(text, -1) {
		l.cut(block, emit)
	}
	for word, count := range freq {
		weight, ok := l.idf[word]
		if !ok {
			weight = l.median
		}
		freq[word] = count * weight
	}
	slices.SortStableFunc(order, func(a, b string) int { return cmp.Compare(freq[b], freq[a]) })
	out := make([]string, 0, min(limit, len(order)))
	seen := map[string]bool{}
	for _, word := range order[:min(limit, len(order))] {
		if !seen[word] {
			out = append(out, word)
			seen[word] = true
		}
		if tokens := parts.FindAllString(word, -1); len(tokens) > 1 {
			for _, token := range tokens {
				if !l.stops[token] && !seen[token] {
					out = append(out, token)
					seen[token] = true
				}
			}
		}
	}
	return out, nil
}
