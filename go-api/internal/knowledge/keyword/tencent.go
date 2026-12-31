package keyword

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/twmb/murmur3"
)

// TencentBM25 implements tcvdb_text 1.1.2's default("zh") model.
// Vocabulary IDs are unsigned MurmurHash3 values, not dictionary offsets.
type TencentBM25 struct {
	lex    *lexicon
	stop   map[string]bool
	params struct {
		B, K1     float64
		Count     int               `json:"doc_count"`
		Average   float64           `json:"average_doc_length"`
		Frequency map[uint32]uint32 `json:"token_freq"`
	}
}

type SparseTerm struct {
	ID     uint32
	Weight float64
}

func LoadTencentBM25(dir string) (*TencentBM25, error) {
	read := func(name, digest string) ([]byte, error) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
			return nil, errors.New("unexpected Tencent text model version")
		}
		return data, nil
	}
	stops, err := read("stopwords.txt", "ac9f1bab326f45f1dde13b017292ced6a703faefaa6a8fd12fb0cf42a7661589")
	if err != nil {
		return nil, err
	}
	raw, err := read("bm25_zh_default.json", "35acbcd5f3d1c187a9cc042cf161320259303e12f5c953b60befcd21083696ac")
	if err != nil {
		return nil, err
	}
	l, err := load()
	if err != nil {
		return nil, err
	}
	m := &TencentBM25{lex: l, stop: map[string]bool{}}
	for line := range strings.SplitSeq(string(stops), "\n") {
		m.stop[strings.TrimRightFunc(line, unicode.IsSpace)] = true
	}
	if err = json.Unmarshal(raw, &m.params); err != nil {
		return nil, err
	}
	return m, nil
}

// Jieba returns single characters outside the dictionary blocks and
// treats CRLF as one token. The normal keyword extractor discards these.
func (l *lexicon) tokenize(text string, emit func(string)) {
	between := func(s string) {
		for len(s) > 0 {
			_, n := utf8.DecodeRuneInString(s)
			if strings.HasPrefix(s, "\r\n") {
				n = 2
			}
			emit(s[:n])
			s = s[n:]
		}
	}
	last := 0
	for _, span := range blocks.FindAllStringIndex(text, -1) {
		between(text[last:span[0]])
		l.cut(text[span[0]:span[1]], emit)
		last = span[1]
	}
	between(text[last:])
}

func (m *TencentBM25) Encode(text string, query bool) []SparseTerm {
	var out []SparseTerm
	total := 0
	counts := map[uint32]int{}
	m.lex.tokenize(text, func(token string) {
		if token == "" || token == " " || m.stop[token] {
			return
		}
		id := murmur3.StringSum32(token)
		if counts[id] == 0 {
			out = append(out, SparseTerm{ID: id})
		}
		counts[id]++
		total++
	})
	if query {
		sum := 0.0
		for i, t := range out {
			df, known := m.params.Frequency[t.ID]
			if !known {
				df = 1
			}
			out[i].Weight = math.Log(float64(m.params.Count+1) / (float64(df) + 0.5))
			sum += out[i].Weight
		}
		for i := range out {
			out[i].Weight /= sum
		}
	} else {
		k := m.params.K1 * (1 - m.params.B + m.params.B*float64(total)/m.params.Average)
		for i, t := range out {
			tf := float64(counts[t.ID])
			out[i].Weight = tf / (k + tf)
		}
	}
	return out
}
