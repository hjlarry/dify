// Package document extracts text from already authorized file bytes. It
// does not accept a file path or fetch any URLs from a document.
package document

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"gopkg.in/yaml.v3"
)

const (
	maxInput  = 64 << 20
	maxOutput = 32 << 20
)

var (
	ErrSize    = errors.New("document exceeds size limit")
	ErrInvalid = errors.New("cannot extract document text")
)

type Unsupported string

func (e Unsupported) Error() string { return string(e) }

type Extractor struct {
	// Partition is the configured unstructured service for binary formats
	// such as old Office documents. There is no implicit public endpoint.
	Partition func(context.Context, string, []byte) (string, error)
}

var mediaExtensions = map[string]string{
	"text/plain": ".txt", "text/html": ".html", "text/htm": ".htm", "text/markdown": ".md", "text/xml": ".xml",
	"application/json": ".json", "application/x-yaml": ".yaml", "text/yaml": ".yaml", "application/pdf": ".pdf", "application/msword": ".doc",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": ".docx", "text/csv": ".csv",
	"application/vnd.ms-excel": ".xls", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": ".xlsx",
	"application/vnd.ms-powerpoint": ".ppt", "application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
	"application/epub+zip": ".epub", "application/vnd.oasis.opendocument.text": ".odt",
	"message/rfc822": ".eml", "application/vnd.ms-outlook": ".msg", "text/vtt": ".vtt", "text/properties": ".properties",
}

func (e Extractor) Extract(ctx context.Context, extension, media string, data []byte) (text string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(data) > maxInput {
		return "", ErrSize
	}
	ext := strings.ToLower(extension)
	if ext == "" {
		if media == "" {
			return "", Unsupported("Unable to determine file type: MIME type or file extension is missing")
		}
		base, _, _ := mime.ParseMediaType(media)
		ext = mediaExtensions[base]
		if ext == "" {
			return "", Unsupported("Unsupported MIME type: " + media)
		}
	}
	switch ext {
	case ".txt", ".markdown", ".md", ".mdx", ".html", ".htm", ".xml",
		".c", ".h", ".cpp", ".hpp", ".cc", ".cxx", ".c++", ".py", ".js", ".ts", ".jsx", ".tsx", ".java", ".php", ".rb", ".go",
		".rs", ".swift", ".kt", ".scala", ".sh", ".bash", ".bat", ".ps1", ".sql", ".r", ".m", ".pl", ".lua", ".vim", ".asm", ".s",
		".css", ".scss", ".less", ".sass", ".ini", ".cfg", ".conf", ".toml", ".env", ".log":
		text = plain(data)
	case ".json":
		text, err = prettyJSON(ctx, strings.TrimPrefix(plain(data), "\ufeff"))
	case ".yaml", ".yml":
		text, err = yamlText(data)
	case ".csv":
		text, err = csvText(ctx, data)
	case ".properties":
		text = properties(plain(data))
	case ".vtt":
		text = plain(data)
		if extension == "" {
			text = captions(text)
		}
	case ".pdf":
		text, err = pdfText(ctx, data)
	case ".docx":
		text, err = wordText(ctx, data)
	case ".xlsx":
		text, err = excelText(ctx, data)
	case ".pptx", ".doc", ".ppt", ".msg", ".odt", ".epub", ".eml", ".xls":
		if e.Partition == nil {
			return "", errors.New("unstructured service unavailable for " + ext)
		}
		text, err = e.Partition(ctx, ext, data)
	default:
		return "", Unsupported("Unsupported Extension Type: " + extension)
	}
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(text) > maxOutput {
		return "", ErrSize
	}
	return strings.ToValidUTF8(text, ""), nil
}

func plain(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	b, err := charmap.Windows1252.NewDecoder().Bytes(data)
	if err != nil {
		return strings.ToValidUTF8(string(data), "")
	}
	return string(b)
}

type limitedText struct{ strings.Builder }

func (b *limitedText) Write(p []byte) (int, error) {
	if len(p) > maxOutput-b.Len() {
		return 0, ErrSize
	}
	return b.Builder.Write(p)
}

func yamlText(data []byte) (string, error) {
	d := yaml.NewDecoder(strings.NewReader(plain(data)))
	var b limitedText
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	for {
		var root yaml.Node
		err := d.Decode(&root)
		if err == io.EOF {
			break
		}
		if err != nil || len(root.Content) != 1 || e.Encode(root.Content[0]) != nil {
			return "", fmt.Errorf("%w: invalid YAML", ErrInvalid)
		}
		if b.Len() > maxOutput {
			return "", ErrSize
		}
	}
	if err := e.Close(); err != nil {
		return "", ErrInvalid
	}
	return b.String(), nil
}

func properties(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		lines[i] = line
		if line == "" || strings.HasPrefix(line, "!") || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			key, val, _ = strings.Cut(line, ":")
		}
		lines[i] = strings.TrimSpace(key) + ": " + strings.TrimSpace(val)
	}
	return strings.Join(lines, "\n")
}

func csvText(ctx context.Context, data []byte) (string, error) {
	d := csv.NewReader(strings.NewReader(strings.TrimPrefix(plain(data), "\ufeff")))
	d.FieldsPerRecord = -1
	d.LazyQuotes = true
	var text strings.Builder
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		row, err := d.Read()
		if err == io.EOF {
			return text.String(), nil
		}
		if err != nil {
			return "", ErrInvalid
		}
		tableRow(&text, row, i == 0, false)
		if text.Len() > maxOutput {
			return "", ErrSize
		}
	}
}

func tableRow(text *strings.Builder, row []string, header, word bool) {
	if len(row) == 0 {
		return
	}
	text.WriteString("| ")
	for i, col := range row {
		if i > 0 {
			text.WriteString(" | ")
		}
		br := " "
		if word {
			br = "<br>"
		}
		text.WriteString(strings.ReplaceAll(strings.ReplaceAll(col, "\r", ""), "\n", br))
	}
	text.WriteString(" |\n")
	if !header {
		return
	}
	text.WriteString("| ")
	for i, col := range row {
		if i > 0 {
			text.WriteString(" | ")
		}
		length := utf8.RuneCountInString(col)
		if word {
			length = 3
		}
		text.WriteString(strings.Repeat("-", length))
	}
	text.WriteString(" |\n")
}
