package crypto

import (
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var contentURL = regexp.MustCompile(`(?:https?://|/files/)[^\s<>"'\x60()\[\]]+`)
var previewPath = regexp.MustCompile(`/files/(?:([\w-]+)/(file|image)-preview|tools/([\w-]+)(\.[^/]+)?)$`)

// RenewMessageLinks operates on stored messages after checking conversation
// ownership. As in Dify's file_url_factory, only display links carrying the
// current signing key's MAC are renewable. Download endpoints use Verify.
func (p Preview) RenewMessageLinks(text, base string, now time.Time) string {
	if !strings.Contains(text, "/files/") {
		return text
	}
	var out strings.Builder
	last := 0
	replacements := map[string]string{}
	for _, at := range contentURL.FindAllStringIndex(text, -1) {
		raw := strings.TrimRight(text[at[0]:at[1]], ".,;")
		if at[0] > 0 && strings.HasPrefix(raw, "/") {
			prev, _ := utf8.DecodeLastRuneInString(text[:at[0]])
			if prev == '/' || prev == '_' || unicode.IsLetter(prev) || unicode.IsDigit(prev) {
				continue
			}
		}
		renewed, ok := replacements[raw]
		if !ok {
			renewed = p.messageURL(raw, base, now)
			replacements[raw] = renewed
		}
		if renewed == raw {
			continue
		}
		out.WriteString(text[last:at[0]])
		out.WriteString(renewed)
		last = at[0] + len(raw)
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

func (p Preview) messageURL(raw, base string, now time.Time) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	m := previewPath.FindStringSubmatch(u.Path)
	if m == nil {
		return raw
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["timestamp"]) != 1 || len(q["nonce"]) != 1 || len(q["sign"]) != 1 {
		return raw
	}
	id, kind := m[1], m[2]
	if m[3] != "" {
		id, kind = m[3], "file"
	}
	if !p.authentic(kind, id, q.Get("timestamp"), q.Get("nonce"), q.Get("sign")) {
		return raw
	}
	var uri string
	if m[3] != "" {
		ext := path.Ext(m[4])
		if len(ext) < 2 || len(ext) > 10 {
			ext = ".bin"
		}
		uri, err = p.ToolURI(id, ext, now)
		if q.Has("as_attachment") {
			uri += "&as_attachment=true"
		}
	} else {
		uri, err = p.URI("file", id, q.Has("as_attachment"), now)
	}
	if err != nil {
		return raw
	}
	return strings.TrimRight(base, "/") + uri
}
