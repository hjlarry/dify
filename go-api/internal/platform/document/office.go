package document

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"github.com/xuri/excelize/v2"
)

func pdfText(ctx context.Context, data []byte) (string, error) {
	return extractPDF(ctx, data, 0, 0)
}

// Positive limits produce a plain-text excerpt with page separators. Full
// document extraction keeps the original page concatenation and size caps.
func extractPDF(ctx context.Context, data []byte, pageLimit, chars int) (text string, err error) {
	// The PDF reader may panic on malformed indirect references before
	// Page.GetPlainText gets an opportunity to return its own error.
	defer func() {
		if recover() != nil {
			text, err = "", ErrInvalid
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrInvalid
	}
	pages := r.NumPage()
	if pages < 0 || pages > 10000 {
		return "", ErrSize
	}
	var b strings.Builder
	for number := 1; number <= pages; number++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if pageLimit > 0 && number > pageLimit {
			return strings.TrimSpace(b.String()) + "\n[TRUNCATED]", nil
		}
		page, err := r.Page(number).GetPlainText(nil)
		if err != nil {
			return "", ErrInvalid
		}
		if len(page) > maxOutput-b.Len() {
			return "", ErrSize
		}
		if pageLimit > 0 && page != "" && b.Len() != 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(strings.TrimPrefix(page, "\n"))
		if chars > 0 && b.Len() >= chars && utf8.RuneCountInString(b.String()) > chars {
			return excerpt(b.String(), chars), nil
		}
	}
	return b.String(), nil
}

func excelText(ctx context.Context, data []byte) (string, error) {
	book, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: maxInput, UnzipXMLSizeLimit: maxInput})
	if err != nil {
		return "", ErrInvalid
	}
	defer func() { _ = book.Close() }()
	var text strings.Builder
	for _, name := range book.GetSheetList() {
		rows, err := book.Rows(name)
		if err != nil {
			return "", ErrInvalid
		}
		err = sheet(ctx, &text, rows)
		closeErr := rows.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", ErrInvalid
		}
	}
	return text.String(), nil
}
func sheet(ctx context.Context, text *strings.Builder, rows *excelize.Rows) error {
	first := true
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		cells, err := rows.Columns()
		if err != nil {
			return ErrInvalid
		}
		if len(cells) == 0 {
			continue
		}
		tableRow(text, cells, first, false)
		if text.Len() > maxOutput {
			return ErrSize
		}
		first = false
	}
	if rows.Error() != nil {
		return ErrInvalid
	}
	if !first {
		text.WriteByte('\n')
	}
	return nil
}

func wordText(ctx context.Context, data []byte) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrInvalid
	}
	var doc *zip.File
	for _, part := range z.File {
		if strings.ToLower(strings.ReplaceAll(part.Name, "\\", "/")) != "word/document.xml" {
			continue
		}
		if doc != nil {
			return "", ErrInvalid
		}
		doc = part
	}
	if doc == nil {
		return "", ErrInvalid
	}
	if doc.UncompressedSize64 > maxInput {
		return "", ErrSize
	}
	r, err := doc.Open()
	if err != nil {
		return "", ErrInvalid
	}
	defer func() { _ = r.Close() }()
	return parseWord(ctx, xml.NewDecoder(io.LimitReader(r, maxInput+1)))
}

// Read paragraph runs in document order, keeping tables between paragraphs.
// Only the main document part is read. No ZIP entry is written to disk.
func parseWord(ctx context.Context, d *xml.Decoder) (string, error) {
	var text, para, table, cell strings.Builder
	var row []string
	var inBody, inText, hasText, hasItem, header, hasParagraph, seenBody bool
	var tables int
	var size int
	appendItem := func(s string) {
		if hasItem {
			text.WriteByte('\n')
		}
		text.WriteString(s)
		hasItem = true
	}
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", ErrInvalid
		}
		switch tok := token.(type) {
		case xml.StartElement:
			switch tok.Name.Local {
			case "body":
				inBody = true
				seenBody = true
			case "tbl":
				tables++
				if tables == 1 {
					table.Reset()
					hasText = false
					header = true
				}
			case "tr":
				if tables == 1 {
					row = nil
				}
			case "tc":
				if tables == 1 {
					cell.Reset()
					hasParagraph = false
				}
			case "p":
				para.Reset()
			case "t":
				inText = true
			case "tab":
				para.WriteByte('\t')
			case "br", "cr":
				para.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				para.Write(tok)
			}
		case xml.EndElement:
			if !inBody {
				continue
			}
			switch tok.Name.Local {
			case "body":
				inBody = false
			case "t":
				inText = false
			case "p":
				switch tables {
				case 0:
					appendItem(para.String())
				case 1:
					if hasParagraph {
						cell.WriteByte('\n')
					}
					cell.WriteString(para.String())
					hasParagraph = true
				}
			case "tc":
				if tables == 1 {
					if strings.TrimSpace(cell.String()) != "" {
						hasText = true
					}
					row = append(row, cell.String())
					if len(row) > 16384 {
						return "", ErrSize
					}
				}
			case "tr":
				if tables == 1 {
					tableRow(&table, row, header, true)
					header = false
				}
			case "tbl":
				if tables == 1 && hasText {
					appendItem(table.String())
				}
				tables--
			}
		}
		size++
		if size > 4000000 || text.Len() > maxOutput || para.Len() > maxOutput || table.Len() > maxOutput || cell.Len() > maxOutput {
			return "", ErrSize
		}
	}
	if !seenBody || tables != 0 {
		return "", ErrInvalid
	}
	return text.String(), nil
}
