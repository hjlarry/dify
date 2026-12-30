package adapter

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"
)

var errArchiveTable = errors.New("invalid workflow archive table")

// WorkflowRunArchiver stores flat rows, encoding structured columns as
// JSON strings before writing Parquet. Read batches, never an entire month.
func writeArchiveTable(ctx context.Context, src io.ReaderAt, size int64, open func() (io.Writer, error), header bool) (wrote bool, err error) {
	file, err := parquet.OpenFile(src, size, parquet.SkipPageIndex(true), parquet.SkipBloomFilters(true))
	if err != nil {
		return false, err
	}
	fields := file.Schema().Fields()
	if len(fields) == 0 {
		return false, nil
	}
	for _, field := range fields {
		if !field.Leaf() || field.Repeated() {
			return false, errArchiveTable
		}
	}
	dest, err := open()
	if err != nil {
		return false, err
	}
	out := bufio.NewWriterSize(dest, 64<<10)
	if header {
		for i, f := range fields {
			if i != 0 {
				out.WriteByte(',')
			}
			quotedArchiveCell(out, f.Name(), false)
		}
		out.WriteByte('\n')
	}
	batch := make([]parquet.Row, 128)
	for _, group := range file.RowGroups() {
		if group.NumRows() == 0 {
			continue
		}
		rows := group.Rows()
		err := appendArchiveRows(ctx, out, rows, batch, fields)
		closeErr := rows.Close()
		if err != nil {
			return false, err
		}
		if closeErr != nil {
			return false, closeErr
		}
	}
	return true, out.Flush()
}

func appendArchiveRows(ctx context.Context, out *bufio.Writer, rows parquet.Rows, batch []parquet.Row, fields []parquet.Field) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := rows.ReadRows(batch)
		for _, row := range batch[:n] {
			if len(row) != len(fields) {
				return errArchiveTable
			}
			for i, v := range row {
				if v.Column() != i {
					return errArchiveTable
				}
				if i > 0 {
					out.WriteByte(',')
				}
				if v.IsNull() {
					continue
				}
				if err := archiveCell(out, v, fields[i].Type().LogicalType()); err != nil {
					return err
				}
			}
			if err := out.WriteByte('\n'); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
}

// Arrow CSV quotes the header and every non-null string. Only string
// columns get the formula escape. Signed numbers keep their numeric type.
func quotedArchiveCell(out *bufio.Writer, s string, protect bool) {
	out.WriteByte('"')
	if protect && len(s) > 0 && strings.IndexByte("=+-@\t\r", s[0]) >= 0 {
		out.WriteByte('\'')
	}
	out.WriteString(strings.ReplaceAll(s, `"`, `""`))
	out.WriteByte('"')
}

func archiveCell(out *bufio.Writer, v parquet.Value, typ *format.LogicalType) error {
	if typ != nil {
		switch {
		case typ.Timestamp != nil:
			if v.Kind() != parquet.Int64 {
				return errArchiveTable
			}
			t := typ.Timestamp
			var ts time.Time
			var layout string
			switch {
			case t.Unit.Millis != nil:
				ts = time.UnixMilli(v.Int64())
				layout = "2006-01-02 15:04:05.000"
			case t.Unit.Micros != nil:
				ts = time.UnixMicro(v.Int64())
				layout = "2006-01-02 15:04:05.000000"
			case t.Unit.Nanos != nil:
				ts = time.Unix(0, v.Int64())
				layout = "2006-01-02 15:04:05.000000000"
			default:
				return errArchiveTable
			}
			if t.IsAdjustedToUTC {
				layout += "Z"
			}
			_, err := out.WriteString(ts.UTC().Format(layout))
			return err
		case typ.Date != nil:
			_, err := out.WriteString(time.Unix(int64(v.Int32())*86400, 0).UTC().Format(time.DateOnly))
			return err
		case typ.Decimal != nil:
			return archiveDecimal(out, v, typ.Decimal.Scale)
		}
	}
	var s string
	switch v.Kind() {
	case parquet.Boolean:
		s = strconv.FormatBool(v.Boolean())
	case parquet.Int32:
		s = strconv.Itoa(int(v.Int32()))
	case parquet.Int64:
		s = strconv.FormatInt(v.Int64(), 10)
	case parquet.Float:
		s = archiveFloat(float64(v.Float()), 32)
	case parquet.Double:
		s = archiveFloat(v.Double(), 64)
	case parquet.ByteArray, parquet.FixedLenByteArray:
		data := v.ByteArray()
		if !utf8.Valid(data) {
			return errArchiveTable
		}
		quotedArchiveCell(out, string(data), typ != nil && typ.UTF8 != nil)
		return nil
	default:
		return errArchiveTable
	}
	_, err := out.WriteString(s)
	return err
}

func archiveFloat(x float64, bits int) string {
	switch {
	case math.IsNaN(x):
		return "nan"
	case math.IsInf(x, 1):
		return "inf"
	case math.IsInf(x, -1):
		return "-inf"
	}
	if a := math.Abs(x); a != 0 && (a < 1e-6 || a >= 1e10) {
		return strings.Replace(strconv.FormatFloat(x, 'e', -1, bits), "e-0", "e-", 1)
	}
	return strconv.FormatFloat(x, 'f', -1, bits)
}

func archiveDecimal(out *bufio.Writer, v parquet.Value, scale int32) error {
	if scale < 0 || scale > 76 {
		return errArchiveTable
	}
	var n big.Int
	switch v.Kind() {
	case parquet.Int32:
		n.SetInt64(int64(v.Int32()))
	case parquet.Int64:
		n.SetInt64(v.Int64())
	case parquet.ByteArray, parquet.FixedLenByteArray:
		b := v.ByteArray()
		if len(b) == 0 || len(b) > 32 {
			return errArchiveTable
		}
		n.SetBytes(b)
		if b[0]&128 != 0 {
			n.Sub(&n, new(big.Int).Lsh(big.NewInt(1), uint(8*len(b))))
		}
	default:
		return errArchiveTable
	}
	if n.Sign() < 0 {
		out.WriteByte('-')
		n.Abs(&n)
	}
	s := n.String()
	if scale > 0 {
		s = strings.Repeat("0", max(0, int(scale)+1-len(s))) + s
		p := len(s) - int(scale)
		s = s[:p] + "." + s[p:]
	}
	_, err := out.WriteString(s)
	return err
}
