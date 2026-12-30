package connection

import (
	"math/big"
	"strings"
	"unicode"
)

// NextName uses the highest complete numeric suffix for this provider and
// credential type. User-chosen names such as "API KEY 2 backup" do not count.
func NextName(kind string, names []string) string {
	label := "API KEY"
	if kind == "oauth2" {
		label = "AUTH"
	}
	var latest big.Int
	for _, name := range names {
		suffix, ok := strings.CutPrefix(strings.TrimSpace(name), label)
		digits := strings.TrimLeftFunc(suffix, unicode.IsSpace)
		if !ok || digits == suffix || digits == "" || strings.Trim(digits, "0123456789") != "" {
			continue
		}
		if n, ok := new(big.Int).SetString(digits, 10); ok && n.Cmp(&latest) > 0 {
			latest.Set(n)
		}
	}
	return label + " " + latest.Add(&latest, big.NewInt(1)).String()
}
