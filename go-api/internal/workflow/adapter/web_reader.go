package adapter

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/langgenius/dify/go-api/internal/platform/document"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

const webReaderAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36"

var webReaderClient = outbound.NewRequestClient(outbound.Timeouts{Connect: 120 * time.Second, Read: 300 * time.Second, Write: 10 * time.Second, Total: 420 * time.Second})

func webMedia(h http.Header) string {
	if raw := h.Get("Content-Type"); raw != "" {
		media, _, _ := strings.Cut(raw, ";")
		return strings.TrimSpace(strings.ToLower(media))
	}
	_, params, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	name, _ := url.PathUnescape(params["filename"])
	media, _, _ := strings.Cut(mime.TypeByExtension(strings.ToLower(path.Ext(name))), ";")
	if media == "" {
		return "None"
	}
	return media
}

func readWebPage(ctx context.Context, client *http.Client, target, agent string) (string, error) {
	if target == "" {
		return "Please input url", nil
	}
	if agent == "" {
		agent = webReaderAgent
	}
	request := func(reqCtx context.Context, method string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(reqCtx, method, target, nil)
		if err != nil {
			return nil, errtext.New("Invalid URL")
		}
		req.Header.Set("User-Agent", agent)
		resp, err := client.Do(req)
		if err != nil {
			return nil, toolRequestError(ctx, err, false)
		}
		return resp, nil
	}
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	head, err := request(probe, http.MethodHead)
	if err != nil {
		cancel()
		return "", err
	}
	_ = head.Body.Close()
	cancel()
	media := "text/html"
	switch head.StatusCode {
	case 200:
		media = webMedia(head.Header)
		switch media {
		case "text/html":
		case "application/pdf", "application/json", "text/plain":
			agent = webReaderAgent
		default:
			return fmt.Sprintf("Unsupported content-type [%s] of URL.", media), nil
		}
	case 403:
		// Some sites reject HEAD. The same outbound policy applies to GET.
	default:
		return fmt.Sprintf("URL returned status code %d.", head.StatusCode), nil
	}
	res, err := request(ctx, http.MethodGet)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != 200 {
		return fmt.Sprintf("URL returned status code %d.", res.StatusCode), nil
	}
	limit := int64(64 << 20)
	if media == "text/html" {
		limit = 8 << 20
	}
	if res.ContentLength > limit {
		return "", document.ErrSize
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return "", toolRequestError(ctx, err, false)
	}
	if int64(len(data)) > limit {
		return "", document.ErrSize
	}
	if media != "text/html" {
		return (document.Extractor{}).Extract(ctx, "", media, data)
	}
	var reader io.Reader = bytes.NewReader(data)
	if !utf8.Valid(data) {
		reader, err = charset.NewReader(reader, res.Header.Get("Content-Type"))
		if err != nil {
			return "", errtext.New("Cannot decode web page")
		}
	}
	return articleText(ctx, reader)
}

func articleBlock(tag string) bool {
	switch tag {
	case "p", "div", "article", "main", "section", "header", "aside", "footer", "figure", "figcaption", "dt", "dd", "blockquote", "pre", "hr", "tr", "td", "th", "ul", "ol", "title", "h1", "h2", "h3", "h4", "h5", "h6":
		return true
	}
	return false
}

// The non-JavaScript reader flattens inline markup, emits a line per block,
// and leaves the byline empty. Title metadata can override the visible title.
func articleText(ctx context.Context, r io.Reader) (string, error) {
	z := html.NewTokenizer(r)
	z.SetMaxBuf(8 << 20)
	var text, block strings.Builder
	title, skip := "", ""
	priority, inTitle := 0, 0
	normalize := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	flush := func() {
		v := normalize(block.String())
		block.Reset()
		if v == "" {
			return
		}
		if inTitle > priority {
			title, priority = v, inTitle
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(v)
	}
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		kind := z.Next()
		if kind == html.ErrorToken {
			if z.Err() != io.EOF {
				return "", z.Err()
			}
			break
		}
		if kind == html.TextToken {
			if skip == "" {
				block.Write(z.Text())
			}
			continue
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken && kind != html.EndTagToken {
			continue
		}
		token := z.Token()
		tag := token.Data
		end := kind == html.EndTagToken
		if skip != "" {
			if tag == skip && end {
				skip = ""
			}
			continue
		}
		if articleBlock(tag) {
			flush()
			inTitle = 0
		}
		if end {
			if tag == "li" {
				block.WriteString(", ")
			}
			continue
		}
		switch tag {
		case "script", "style", "nav", "form", "noscript", "svg", "iframe", "template":
			if kind != html.SelfClosingTagToken {
				skip = tag
			}
		case "br":
			block.WriteByte(' ')
		case "li":
			block.WriteString("* ")
		case "title":
			inTitle = 1
		case "h1", "h2", "meta":
			attrs := map[string]string{}
			for _, a := range token.Attr {
				attrs[a.Key] = a.Val
			}
			if tag == "meta" {
				if value := normalize(attrs["content"]); value != "" {
					if attrs["property"] == "og:title" {
						title, priority = value, 4
					} else if attrs["itemprop"] == "headline" && priority < 2 {
						title, priority = value, 2
					}
				}
			} else if attrs["class"] == "entry-title" || attrs["itemprop"] == "headline" {
				inTitle = 3
			}
		}
	}
	flush()
	if text.Len() == 0 {
		return "", nil
	}
	return "\nTITLE: " + title + "\nAUTHOR: \nTEXT:\n\n" + text.String() + "\n", nil
}
