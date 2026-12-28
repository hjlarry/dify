package domain

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

type CSVBatch struct {
	Job    Job
	Report ImportReport
}

func ParseSegmentCSV(data []byte, form string) ([]SegmentInput, ImportReport) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	report := ImportReport{Errors: []ImportIssue{}}
	var valid []SegmentInput
	header, columns := 0, 0
	invalidHeader := false
	for {
		start := reader.InputOffset()
		cells, err := reader.Read()
		if err == io.EOF {
			break
		}
		raw := data[start:reader.InputOffset()]
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		line := 1
		issue := ""
		if err != nil {
			var parse *csv.ParseError
			if errors.As(err, &parse) {
				line = parse.StartLine
			}
			issue = "Invalid CSV: invalid quotation."
		} else {
			line, _ = reader.FieldPos(0)
			if !utf8.Valid(raw) {
				issue = "Invalid UTF-8. Save the CSV as UTF-8."
			}
		}
		if header == 0 {
			header, columns = line, len(cells)
			if issue == "" && form == "qa_model" && columns < 2 {
				issue = "The header must include question and answer columns."
			}
			if issue != "" {
				invalidHeader = true
				report.Errors = append(report.Errors, ImportIssue{line, issue})
			}
			continue
		}
		if invalidHeader {
			report.Failed++
			continue
		}
		if issue != "" {
			report.Reject(line, issue)
			continue
		}
		if len(cells) > columns {
			report.Reject(line, "More columns than the CSV header.")
			continue
		}
		input := SegmentInput{Content: &cells[0]}
		if form == "qa_model" && len(cells) > 1 {
			input.Answer = &cells[1]
		}
		if strings.ContainsRune(cells[0], 0) || input.Answer != nil && strings.ContainsRune(*input.Answer, 0) {
			report.Reject(line, "Segment text cannot contain a NUL character.")
			continue
		}
		if err = input.Validate(form, true, 0); err != nil {
			reason := err.Error()
			if form == "qa_model" && input.Answer != nil && *input.Answer == "" {
				reason = "Answer is required"
			}
			report.Reject(line, reason)
			continue
		}
		valid = append(valid, input)
	}
	if header == 0 {
		report.Errors = append(report.Errors, ImportIssue{Message: "The CSV file is empty."})
	} else if len(valid) == 0 && len(report.Errors) == 0 {
		report.Errors = append(report.Errors, ImportIssue{header, "The CSV contains a header but no data rows."})
	}
	report.Success = len(valid)
	return valid, report
}
