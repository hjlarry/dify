package adapter

import (
	"context"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

// parquet.Group orders fields alphabetically. Keep the published CSV
// column order stable across Go and PyArrow bundles within a month.
type archiveColumns struct {
	parquet.Group
	names []string
}

func (g archiveColumns) Fields() []parquet.Field {
	fields := g.Group.Fields()
	slices.SortFunc(fields, func(a, b parquet.Field) int { return slices.Index(g.names, a.Name()) - slices.Index(g.names, b.Name()) })
	return fields
}

func archiveSchema(names []string) *parquet.Schema {
	g := archiveColumns{Group: parquet.Group{}, names: names}
	for _, col := range names {
		var node parquet.Node
		switch archive.Kind(col) {
		case archive.Timestamp:
			node = parquet.TimestampAdjusted(parquet.Microsecond, false)
		case archive.Integer:
			node = parquet.Leaf(parquet.Int64Type)
		case archive.Decimal:
			node = parquet.Leaf(parquet.DoubleType)
		default:
			node = parquet.String()
		}
		g.Group[col] = parquet.Optional(node)
	}
	return parquet.NewSchema("schema", g)
}

func archiveValue(name string, data any) (parquet.Value, error) {
	switch archive.Kind(name) {
	case archive.Timestamp:
		if v, ok := data.(time.Time); ok && v.Nanosecond()%1000 == 0 && v.Year() >= 1 && v.Year() <= 9999 {
			return parquet.Int64Value(v.UnixMicro()), nil
		}
	case archive.Integer:
		if v, ok := data.(int64); ok {
			return parquet.Int64Value(v), nil
		}
	case archive.Decimal:
		if v, ok := data.(float64); ok && !math.IsNaN(v) && !math.IsInf(v, 0) {
			return parquet.DoubleValue(v), nil
		}
	default:
		if v, ok := data.(string); ok && utf8.ValidString(v) && !strings.ContainsRune(v, 0) {
			return parquet.ValueOf(v), nil
		}
	}
	return parquet.Value{}, errArchiveTable
}

func encodeArchiveTable(ctx context.Context, out io.Writer, table string, records []archive.Record) error {
	names := archive.Columns(table)
	if len(names) == 0 {
		return errArchiveTable
	}
	if len(records) == 0 {
		names = nil
	} // PyArrow writes an empty schema for an empty table.
	w := parquet.NewWriter(out, archiveSchema(names), parquet.Compression(&zstd.Codec{}))
	batch := make([]parquet.Row, 0, 128)
	for i, record := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(record) != len(names) {
			return errArchiveTable
		}
		row := make(parquet.Row, len(names))
		for j, col := range names {
			v, ok := record[col]
			if !ok {
				return errArchiveTable
			}
			if v == nil {
				row[j] = parquet.NullValue().Level(0, 0, j)
				continue
			}
			x, err := archiveValue(col, v)
			if err != nil {
				return err
			}
			row[j] = x.Level(0, 1, j)
		}
		batch = append(batch, row)
		if len(batch) == cap(batch) || i+1 == len(records) {
			if _, err := w.WriteRows(batch); err != nil {
				return err
			}
			batch = batch[:0]
		}
	}
	return w.Close()
}

func visitArchiveRows(ctx context.Context, file *parquet.File, visit func(parquet.Row) error) error {
	width := len(file.Schema().Fields())
	batch := make([]parquet.Row, 128)
	remaining := file.NumRows()
	for _, group := range file.RowGroups() {
		if group.NumRows() == 0 {
			continue
		}
		if group.NumRows() < 0 || group.NumRows() > remaining {
			return errArchiveTable
		}
		if err := visitArchiveGroup(ctx, group, batch, width, visit); err != nil {
			return err
		}
		remaining -= group.NumRows()
	}
	if remaining != 0 {
		return errArchiveTable
	}
	return ctx.Err()
}

func visitArchiveGroup(ctx context.Context, group parquet.RowGroup, batch []parquet.Row, width int, visit func(parquet.Row) error) (err error) {
	rows := group.Rows()
	defer func() {
		if e := rows.Close(); err == nil {
			err = e
		}
	}()
	var count int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, e := rows.ReadRows(batch)
		count += int64(n)
		if count > group.NumRows() {
			return errArchiveTable
		}
		for _, row := range batch[:n] {
			if len(row) != width {
				return errArchiveTable
			}
			for i, v := range row {
				if v.Column() != i {
					return errArchiveTable
				}
			}
			if err := visit(row); err != nil {
				return err
			}
		}
		if e == io.EOF {
			if count != group.NumRows() {
				return errArchiveTable
			}
			return nil
		}
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
}

func archiveField(field parquet.Field, v parquet.Value) (any, error) {
	if v.IsNull() {
		return nil, nil
	}
	logical := field.Type().LogicalType()
	switch archive.Kind(field.Name()) {
	case archive.Timestamp:
		if v.Kind() == parquet.Int64 && logical != nil && logical.Timestamp != nil && logical.Timestamp.Unit.Micros != nil && !logical.Timestamp.IsAdjustedToUTC {
			t := time.UnixMicro(v.Int64()).UTC()
			if t.Year() >= 1 && t.Year() <= 9999 {
				return t, nil
			}
		}
	case archive.Integer:
		if v.Kind() == parquet.Int64 && (logical == nil || logical.Integer != nil && logical.Integer.IsSigned) {
			return v.Int64(), nil
		}
	case archive.Decimal:
		if v.Kind() == parquet.Double && !math.IsInf(v.Double(), 0) && !math.IsNaN(v.Double()) {
			return v.Double(), nil
		}
	default:
		if v.Kind() == parquet.ByteArray && logical != nil && logical.UTF8 != nil && utf8.Valid(v.ByteArray()) {
			text := string(v.ByteArray())
			if !strings.ContainsRune(text, 0) {
				return text, nil
			}
		}
	}
	return nil, errArchiveTable
}

// Old bundles can lack a later nullable column. Leave it NULL and require
// the live value to match before deleting any source rows.
func decodeArchiveTable(ctx context.Context, src io.ReaderAt, size int64, table string, expected int64) ([]archive.Record, error) {
	columns := archive.Columns(table)
	if len(columns) == 0 || expected < 0 {
		return nil, errArchiveTable
	}
	file, err := parquet.OpenFile(src, size, parquet.SkipPageIndex(true), parquet.SkipBloomFilters(true))
	if err != nil || file.NumRows() != expected {
		return nil, errArchiveTable
	}
	fields := file.Schema().Fields()
	seen := map[string]bool{}
	for _, f := range fields {
		if !f.Leaf() || f.Repeated() || seen[f.Name()] || !slices.Contains(columns, f.Name()) {
			return nil, errArchiveTable
		}
		seen[f.Name()] = true
	}
	if expected > 0 && !seen["id"] {
		return nil, errArchiveTable
	}
	var records []archive.Record
	err = visitArchiveRows(ctx, file, func(row parquet.Row) error {
		record := make(archive.Record, len(columns))
		for _, col := range columns {
			record[col] = nil
		}
		for i, v := range row {
			x, err := archiveField(fields[i], v)
			if err != nil {
				return err
			}
			record[fields[i].Name()] = x
		}
		records = append(records, record)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}
