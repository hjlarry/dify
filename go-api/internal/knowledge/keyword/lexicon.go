// Package keyword reads and writes Dify's keyword tables and extracts
// search terms using the 1.21.1 dictionary, HMM and stopwords.
package keyword

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Data from Jieba 0.42.1 (MIT, see LICENSE.jieba) and Dify's stopword
// list. The offline exporter and the pinned Python comparisons live in testdata.
//
//go:embed jieba.gz
var compressed []byte

type lexicon struct {
	totalLog, median float64
	words, idf       map[string]float64
	widths           map[rune]int
	stops            map[string]bool
	initial          [4]float64
	transition       [4][4]float64
	emission         [4]map[rune]float64
}

var load = sync.OnceValues(func() (*lexicon, error) {
	z, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer func() { _ = z.Close() }()
	r := bufio.NewReader(z)
	lex := &lexicon{words: make(map[string]float64, 350000), idf: make(map[string]float64, 271000), widths: map[rune]int{}, stops: map[string]bool{}}
	header, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	var total int
	if _, err = fmt.Sscan(header, &total, &lex.median); err != nil {
		return nil, err
	}
	lex.totalLog = math.Log(float64(total))
	for section, m := range []map[string]float64{lex.words, lex.idf} {
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return nil, err
			}
			if line == "\n" {
				break
			}
			i := strings.LastIndexByte(line, ' ')
			if i < 1 {
				return nil, fmt.Errorf("invalid keyword lexicon entry")
			}
			token := line[:i]
			v, err := strconv.ParseFloat(line[i+1:len(line)-1], 64)
			if err != nil {
				return nil, err
			}
			if section == 0 {
				c, _ := utf8.DecodeRuneInString(token)
				lex.widths[c] = max(lex.widths[c], len(token))
				v = math.Log(v) - lex.totalLog
			}
			m[token] = v
		}
	}
	var hmm struct {
		Initial    [4]float64
		Transition [4][4]float64
		Emission   [4]map[string]float64
		Stop       []string
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &hmm); err != nil {
		return nil, err
	}
	lex.initial, lex.transition = hmm.Initial, hmm.Transition
	for i, state := range hmm.Emission {
		lex.emission[i] = make(map[rune]float64, len(state))
		for key, score := range state {
			c, _ := utf8.DecodeRuneInString(key)
			lex.emission[i][c] = score
		}
	}
	for _, word := range hmm.Stop {
		lex.stops[word] = true
	}
	return lex, nil
})
