package keyword

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Generated from Jieba 0.42.1 posseg (LICENSE.jieba). See testdata/oracle.py.
//
//go:embed oracle-pos.gz
var oraclePOS []byte

type posState struct {
	Span     string
	Keep     bool
	Start    float64
	Incoming map[int]float64
	Emission map[string]float64
}

type posModel struct {
	Words, Stop map[string]bool
	Allowed     map[string][]int
	States      []posState
}

var loadPOS = sync.OnceValues(func() (*posModel, error) {
	z, err := gzip.NewReader(bytes.NewReader(oraclePOS))
	if err != nil {
		return nil, err
	}
	defer func() { _ = z.Close() }()
	m := new(posModel)
	if err = json.NewDecoder(z).Decode(m); err != nil {
		return nil, err
	}
	if len(m.States) != 256 {
		return nil, errors.New("invalid part of speech model")
	}
	return m, nil
})

func (s *posState) emission(ch string) float64 {
	if p, ok := s.Emission[ch]; ok {
		return p
	}
	return -3.14e100
}

// Jieba's POS Viterbi model restricts each character to known states,
// falling back to the reachable states when none of those are possible.
// States are stored in tuple order to reproduce Python's max() tie break.
func (m *posModel) tag(text string, emit func(string, bool)) {
	runes := []rune(text)
	trace := make([][256]byte, len(runes))
	var prev [256]float64
	for i, r := range runes {
		ch := string(r)
		var cur [256]float64
		for j := range cur {
			cur[j] = math.Inf(-1)
		}
		allowed := m.Allowed[ch]
		advance := func(to int) bool {
			state := &m.States[to]
			e := state.emission(ch)
			if i == 0 {
				cur[to] = state.Start + e
				return true
			}
			for from, w := range state.Incoming {
				if math.IsInf(prev[from], -1) {
					continue
				}
				score := prev[from] + w + e
				if score > cur[to] || score == cur[to] && from > int(trace[i][to]) {
					cur[to] = score
					trace[i][to] = byte(from)
				}
			}
			return !math.IsInf(cur[to], -1)
		}
		reached := false
		for _, j := range allowed {
			if advance(j) {
				reached = true
			}
		}
		if !reached {
			for j := range cur {
				advance(j)
			}
		}
		prev = cur
	}
	best := 0
	for i := range prev {
		if prev[i] >= prev[best] {
			best = i
		}
	}
	path := make([]byte, len(runes))
	for i := len(path) - 1; i >= 0; i-- {
		path[i] = byte(best)
		best = int(trace[i][best])
	}
	begin, next := 0, 0
	for i, id := range path {
		state := m.States[id]
		switch state.Span {
		case "B":
			begin = i
		case "E":
			emit(string(runes[begin:i+1]), state.Keep)
			next = i + 1
		case "S":
			emit(string(runes[i]), state.Keep)
			next = i + 1
		}
	}
	if next < len(runes) {
		emit(string(runes[next:]), m.States[path[next]].Keep)
	}
}

var (
	oracleHan    = regexp.MustCompile(`[一-龥]`)
	oracleBlocks = regexp.MustCompile(`[一-鿕A-Za-z0-9+#&._]+`)
	oracleParts  = regexp.MustCompile(`[一-鿕]+|[.0-9]+|[a-zA-Z0-9]+|[^一-鿕A-Za-z0-9.]+`)
)

func (m *posModel) entities(l *lexicon, text string) []string {
	var terms []string
	var current strings.Builder
	emit := func(word string, keep bool) {
		if keep {
			current.WriteString(word)
		} else if current.Len() != 0 {
			terms = append(terms, current.String())
			current.Reset()
		}
	}
	known := func(w string) { emit(w, m.Words[w]) }
	detail := func(s string) {
		for _, word := range oracleParts.FindAllString(s, -1) {
			first, _ := utf8.DecodeRuneInString(word)
			if first >= '一' && first <= '鿕' {
				m.tag(word, emit)
			} else {
				emit(word, first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z')
			}
		}
	}
	for _, block := range oracleBlocks.FindAllString(text, -1) {
		l.segment(block, known, detail)
		emit("", false)
	}
	return terms
}

// OracleText supplies the bound CONTAINS expression for the 1.21.1
// WORLD_LEXER index. Only the Chinese path uses part-of-speech tags.
func OracleText(query string) (string, error) {
	m, err := loadPOS()
	if err != nil {
		return "", err
	}
	if oracleHan.MatchString(query) {
		l, err := load()
		if err != nil {
			return "", err
		}
		return strings.Join(m.entities(l, query), " ACCUM "), nil
	}
	// After removal of punctuation, these are the remaining Treebank
	// contractions. Stop word lookup is case-sensitive in the old driver.
	plain := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == ' ' {
			return r
		}
		return -1
	}, query)
	var terms []string
	add := func(w string) {
		if !m.Stop[w] {
			terms = append(terms, w)
		}
	}
	for _, w := range strings.Fields(plain) {
		switch strings.ToLower(w) {
		case "cannot", "gimme", "gonna", "gotta", "lemme", "wanna":
			add(w[:3])
			add(w[3:])
		default:
			add(w)
		}
	}
	return strings.Join(terms, " ACCUM "), nil
}
