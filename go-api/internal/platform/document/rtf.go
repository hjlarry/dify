package document

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	rtfControl    = regexp.MustCompile(`^\\([a-zA-Z]+)(-?[0-9]+)? ?`)
	trailingSpace = regexp.MustCompile(`[ \t]+\n`)
	blankLines    = regexp.MustCompile(`\n{3,}`)
)

func excerpt(s string, chars int) string {
	s = strings.TrimSpace(s)
	if chars <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= chars {
		return s
	}
	for i := range s {
		if chars == 0 {
			return s[:i] + "\n[TRUNCATED]"
		}
		chars--
	}
	return s
}

// RTF control words use signed UTF-16 code units. Preserve surrogate pairs
// until after stripping each group's fallback bytes, then truncate by rune.
func rtfText(ctx context.Context, data []byte, limit int) (string, error) {
	var units []uint16
	var stack []int
	skip, fallback, hidden := 1, 0, 0
	unicode := utf8.Valid(data)
	for i := 0; i < len(data); {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if len(units) > maxOutput/2 {
			return "", ErrSize
		}
		c := data[i]
		switch {
		case c == '{':
			if len(stack) > 4096 {
				return "", ErrSize
			}
			stack = append(stack, skip)
			fallback = 0
			i++
			if hidden == 0 && i+1 < len(data) && data[i] == '\\' && data[i+1] == '*' {
				hidden = len(stack)
			}
		case c == '}':
			if hidden == len(stack) {
				hidden = 0
			}
			fallback, skip = 0, 1
			if n := len(stack); n > 0 {
				skip = stack[n-1]
				stack = stack[:n-1]
			}
			i++
		case hidden > 0:
			i++
		case c != '\\':
			if fallback > 0 {
				if c != '\r' && c != '\n' && c != 0 {
					fallback--
				}
				i++
				continue
			}
			r, n := rune(c), 1
			if unicode {
				r, n = utf8.DecodeRune(data[i:])
			}
			if r == '\r' {
				r = '\n'
			}
			units = utf16.AppendRune(units, r)
			i += n
		default:
			if m := rtfControl.FindSubmatch(data[i:]); m != nil {
				i += len(m[0])
				word := string(m[1])
				value, err := strconv.Atoi(string(m[2]))
				if word == "bin" && err == nil {
					i += min(len(data)-i, max(0, value))
				}
				if fallback > 0 {
					fallback--
					continue
				}
				switch word {
				case "uc":
					if err == nil {
						skip = max(0, value)
					}
				case "par", "line":
					units = append(units, '\n')
				case "tab":
					units = append(units, '\t')
				case "u":
					if err == nil {
						units = append(units, uint16(value))
						fallback = skip
					}
				}
				continue
			}
			i++
			if i == len(data) {
				break
			}
			r := uint64(data[i])
			i++
			if r == '\'' {
				if len(data)-i < 2 {
					return "", ErrInvalid
				}
				n, err := strconv.ParseUint(string(data[i:i+2]), 16, 8)
				i += 2
				if err != nil {
					continue
				}
				r = n
			}
			if fallback > 0 {
				fallback--
			} else {
				units = append(units, uint16(r))
			}
		}
	}
	text := trailingSpace.ReplaceAllString(string(utf16.Decode(units)), "\n")
	return excerpt(blankLines.ReplaceAllString(text, "\n\n"), limit), nil
}
