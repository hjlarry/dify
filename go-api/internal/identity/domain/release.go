package domain

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
)

const InstalledVersion = "1.21.1"

type Release struct {
	Version string `json:"version"`
	Notes   string `json:"release_notes"`
}

type ReleaseLookup func(context.Context, string) (Release, error)

// Version checks use the Python packaging version order used by the console.
// Compare decimal strings by length so a large epoch or component cannot wrap.
var releasePattern = regexp.MustCompile(`(?i)^v?(?:([0-9]+)!)?([0-9]+(?:\.[0-9]+)*)(?:[-_.]?(a|alpha|b|beta|c|rc|pre|preview)[-_.]?([0-9]*))?(?:-([0-9]+)|[-_.]?(post|rev|r)[-_.]?([0-9]*))?(?:[-_.]?(dev)[-_.]?([0-9]*))?(?:\+([a-z0-9]+(?:[-_.][a-z0-9]+)*))?$`)

type releaseVersion struct {
	epoch           string
	release         []string
	pre             int
	serial          string
	hasPost, hasDev bool
	post, dev       string
	local           []string
}

func parseRelease(raw string) (releaseVersion, bool) {
	m := releasePattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(raw)))
	if m == nil {
		return releaseVersion{}, false
	}
	v := releaseVersion{epoch: m[1], release: strings.Split(m[2], "."), pre: 4, serial: m[4], hasPost: m[5] != "" || m[6] != "", post: m[5] + m[7], hasDev: m[8] != "", dev: m[9]}
	switch m[3] {
	case "a", "alpha":
		v.pre = 1
	case "b", "beta":
		v.pre = 2
	case "c", "rc", "pre", "preview":
		v.pre = 3
	default:
		if v.hasDev && !v.hasPost {
			v.pre = 0
		}
	}
	if m[10] != "" {
		v.local = strings.FieldsFunc(m[10], func(c rune) bool { return c == '.' || c == '_' || c == '-' })
	}
	for len(v.release) > 0 && strings.Trim(v.release[len(v.release)-1], "0") == "" {
		v.release = v.release[:len(v.release)-1]
	}
	return v, true
}

func decimalOrder(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

func localOrder(a, b string) int {
	an, bn := strings.Trim(a, "0123456789") == "", strings.Trim(b, "0123456789") == ""
	switch {
	case an && bn:
		return decimalOrder(a, b)
	case an:
		return 1
	case bn:
		return -1
	default:
		return strings.Compare(a, b)
	}
}

func IsUpgrade(latest, current string) bool {
	a, ok := parseRelease(latest)
	if !ok {
		return false
	}
	b, ok := parseRelease(current)
	if !ok {
		return false
	}
	if first := cmp.Or(decimalOrder(a.epoch, b.epoch), slices.CompareFunc(a.release, b.release, decimalOrder), cmp.Compare(a.pre, b.pre), decimalOrder(a.serial, b.serial)); first != 0 {
		return first > 0
	}
	if a.hasPost != b.hasPost {
		return a.hasPost
	}
	if c := decimalOrder(a.post, b.post); c != 0 {
		return c > 0
	}
	if a.hasDev != b.hasDev {
		return b.hasDev
	}
	return cmp.Or(decimalOrder(a.dev, b.dev), slices.CompareFunc(a.local, b.local, localOrder)) > 0
}
