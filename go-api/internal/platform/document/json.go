package document

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
)

// Preserve field order and Unicode. Check the rendered length incrementally
// because indentation alone can expand a small nested input substantially.
func prettyJSON(ctx context.Context, source string) (string, error) {
	d := json.NewDecoder(strings.NewReader(source))
	d.UseNumber()
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	var write func(int) error
	write = func(depth int) error {
		if depth > 256 || b.Len() > maxOutput {
			return ErrSize
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		value, err := d.Token()
		if err != nil {
			return ErrInvalid
		}
		open, ok := value.(json.Delim)
		if !ok {
			if e.Encode(value) != nil {
				return ErrInvalid
			}
			b.Truncate(b.Len() - 1)
			return nil
		}
		if open != '{' && open != '[' {
			return ErrInvalid
		}
		b.WriteByte(byte(open))
		nonempty := false
		pad := strings.Repeat("  ", depth)
		for d.More() {
			if nonempty {
				b.WriteByte(',')
			}
			nonempty = true
			b.WriteByte('\n')
			b.WriteString(pad)
			b.WriteString("  ")
			if open == '{' {
				key, err := d.Token()
				if err != nil || e.Encode(key) != nil {
					return ErrInvalid
				}
				b.Truncate(b.Len() - 1)
				b.WriteString(": ")
			}
			if err := write(depth + 1); err != nil {
				return err
			}
		}
		if nonempty {
			b.WriteByte('\n')
			b.WriteString(pad)
		}
		end, err := d.Token()
		if err != nil {
			return ErrInvalid
		}
		close, ok := end.(json.Delim)
		if !ok {
			return ErrInvalid
		}
		b.WriteByte(byte(close))
		return nil
	}
	if err := write(0); err != nil {
		return "", err
	}
	if _, err := d.Token(); err != io.EOF {
		return "", ErrInvalid
	}
	return b.String(), nil
}
