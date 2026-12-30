package domain

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var letter = regexp.MustCompile("[a-zA-Z]")
var digit = regexp.MustCompile(`\p{Nd}`)

func ValidPassword(password string) bool {
	return utf8.RuneCountInString(password) >= 8 && !strings.Contains(password, "\n") && letter.MatchString(password) && digit.MatchString(password)
}

var ErrInvalidPassword = Reject(400, "invalid_password", "Password must contain letters and numbers, and the length must be at least 8 characters.")
