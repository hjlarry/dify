package document

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// An Office excerpt is flat text, without the Markdown tables or remote
// conversion used for indexed documents. Read only the referenced XML parts.
type officePreview struct {
	ctx          context.Context
	parts        map[string]*zip.File
	left         int64
	text         strings.Builder
	chars, limit int
}

var errEnoughText = errors.New("excerpt is complete")

func (o *officePreview) add(text string) error {
	if text == "" {
		return nil
	}
	if o.text.Len() > 0 {
		o.text.WriteByte('\n')
		o.chars++
	}
	o.chars += utf8.RuneCountInString(text)
	o.text.WriteString(text)
	if o.chars > o.limit {
		return errEnoughText
	}
	return nil
}

func (o *officePreview) walk(name string, visit func(xml.Token, string) error) error {
	f := o.parts[name]
	if f == nil {
		return nil
	}
	if f.UncompressedSize64 > uint64(o.left) {
		return ErrSize
	}
	o.left -= int64(f.UncompressedSize64)
	r, err := f.Open()
	if err != nil {
		return ErrInvalid
	}
	defer func() { _ = r.Close() }()
	decoder := xml.NewDecoder(io.LimitReader(r, int64(f.UncompressedSize64)+1))
	var stack []string
	for {
		if err = o.ctx.Err(); err != nil {
			return err
		}
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return ErrInvalid
		}
		if _, ok := token.(xml.EndElement); ok {
			if len(stack) == 0 {
				return ErrInvalid
			}
			stack = stack[:len(stack)-1]
		}
		parent := ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		if err = visit(token, parent); err != nil {
			return err
		}
		if tag, ok := token.(xml.StartElement); ok {
			if len(stack) > 4096 {
				return ErrSize
			}
			stack = append(stack, tag.Name.Local)
		}
	}
}

// Decode text nodes without splitting XML entities into separate paragraphs.
func (o *officePreview) texts(name string, fn func(string) error) error {
	var text strings.Builder
	return o.walk(name, func(token xml.Token, parent string) error {
		switch v := token.(type) {
		case xml.CharData:
			if parent == "t" {
				text.Write(v)
			}
		case xml.EndElement:
			if v.Name.Local == "t" && text.Len() != 0 {
				value := text.String()
				text.Reset()
				return fn(value)
			}
		}
		return nil
	})
}

func (o *officePreview) word(names []string) error {
	inline := map[string]string{"tab": "\t", "br": "\n", "cr": "\n", "softHyphen": "\u00ad", "noBreakHyphen": "\u2011"}
	for _, name := range names {
		if name != "word/document.xml" && !strings.HasPrefix(name, "word/header") && !strings.HasPrefix(name, "word/footer") {
			continue
		}
		var para strings.Builder
		flush := func() error { v := para.String(); para.Reset(); return o.add(v) }
		err := o.walk(name, func(token xml.Token, parent string) error {
			switch v := token.(type) {
			case xml.StartElement:
				if v.Name.Local == "p" {
					return flush()
				}
			case xml.CharData:
				if parent == "t" {
					para.Write(v)
				}
			case xml.EndElement:
				tag := v.Name.Local
				if tag == "p" {
					return flush()
				}
				if parent == "r" || tag == "br" && parent == "p" {
					para.WriteString(inline[tag])
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err = flush(); err != nil {
			return err
		}
	}
	return nil
}

func attr(el xml.StartElement, key string) string {
	for _, a := range el.Attr {
		if a.Name.Local == key {
			return a.Value
		}
	}
	return ""
}

func (o *officePreview) sheet(names []string) error {
	var shared []string
	if err := o.texts("xl/sharedStrings.xml", func(s string) error {
		if len(shared) >= 1<<20 {
			return ErrSize
		}
		shared = append(shared, s)
		return nil
	}); err != nil {
		return err
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "xl/worksheets/sheet") || !strings.HasSuffix(name, ".xml") {
			continue
		}
		var value, cell strings.Builder
		sharedCell := false
		err := o.walk(name, func(token xml.Token, parent string) error {
			switch v := token.(type) {
			case xml.StartElement:
				if v.Name.Local == "c" {
					cell.Reset()
					sharedCell = attr(v, "t") == "s"
				}
			case xml.CharData:
				if parent == "t" || parent == "v" {
					value.Write(v)
				}
			case xml.EndElement:
				switch v.Name.Local {
				case "t", "v":
					if value.Len() > 0 {
						if cell.Len() > 0 {
							cell.WriteByte(' ')
						}
						cell.WriteString(value.String())
						value.Reset()
					}
				case "c":
					if !sharedCell {
						return o.add(cell.String())
					}
					index, err := strconv.Atoi(cell.String())
					if err == nil && index >= 0 && index < len(shared) {
						return o.add(shared[index])
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (o *officePreview) slides(names []string) error {
	const list = "ppt/presentation.xml"
	const relations = "ppt/_rels/presentation.xml.rels"
	if o.parts[list] == nil || o.parts[relations] == nil {
		for _, name := range names {
			if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
				if err := o.texts(name, o.add); err != nil {
					return err
				}
			}
		}
		return nil
	}
	targets := map[string]string{}
	if err := o.walk(relations, func(token xml.Token, parent string) error {
		el, ok := token.(xml.StartElement)
		if !ok || el.Name.Local != "Relationship" || attr(el, "TargetMode") == "External" || !strings.HasSuffix(attr(el, "Type"), "/slide") {
			return nil
		}
		target, id := attr(el, "Target"), attr(el, "Id")
		if id == "" || target == "" {
			return nil
		}
		if !strings.HasPrefix(target, "/") {
			target = path.Join("ppt", target)
		}
		targets[id] = strings.TrimLeft(path.Clean(target), "/")
		return nil
	}); err != nil {
		return err
	}
	return o.walk(list, func(token xml.Token, parent string) error {
		if el, ok := token.(xml.StartElement); ok && el.Name.Local == "sldId" {
			for _, a := range el.Attr {
				if a.Name.Local == "id" && a.Name.Space != "" {
					if name, ok := targets[a.Value]; ok {
						return o.texts(name, o.add)
					}
				}
			}
		}
		return nil
	})
}

func officeExcerpt(ctx context.Context, ext string, data []byte, chars int) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrInvalid
	}
	o := officePreview{ctx: ctx, parts: map[string]*zip.File{}, left: maxInput, limit: chars}
	for _, f := range z.File {
		if o.parts[f.Name] != nil {
			return "", ErrInvalid
		}
		o.parts[f.Name] = f
	}
	names := slices.Sorted(maps.Keys(o.parts))
	switch ext {
	case ".docx":
		err = o.word(names)
	case ".xlsx":
		err = o.sheet(names)
	case ".pptx":
		err = o.slides(names)
	}
	if err != nil && !errors.Is(err, errEnoughText) {
		return "", err
	}
	return excerpt(o.text.String(), chars), nil
}
