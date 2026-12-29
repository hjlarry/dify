package domain

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

type Candidate struct {
	Filename string `json:"filename"`
	Path     string `json:"path"`
	Size     *int64 `json:"size"`
	Mime     string `json:"mime_type"`
}

type CheckResult struct {
	Candidate
	Extension string       `json:"extension"`
	Errors    []CheckError `json:"errors"`
}
type CheckError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var suffixPattern = regexp.MustCompile("^[.][A-Za-z0-9][A-Za-z0-9._+-]*$")

func (d Draft) CheckFiles(items []Candidate) (map[string]CheckResult, error) {
	if len(items) > 100 {
		return nil, invalid("at most 100 files can be checked")
	}
	existing, seen := map[string]bool{}, map[string]bool{}
	for _, f := range d.Files {
		existing[f.Path] = f.Kind == "file"
	}
	result := make(map[string]CheckResult, len(items))
	for _, item := range items {
		if item.Filename == "" || utf8.RuneCountInString(item.Filename) > 255 || item.Size == nil || *item.Size < 0 || utf8.RuneCountInString(item.Mime) > 255 {
			return nil, invalid("invalid file candidate")
		}
		pathValue := item.Path
		if pathValue == "" {
			pathValue = item.Filename
		}
		name, err := Path(pathValue)
		if err != nil {
			name = strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(pathValue), "\\", "/"), "/")
		}
		filename := path.Base(name)
		suffix := path.Ext(filename)
		if !strings.Contains(strings.TrimLeft(filename, "."), ".") {
			suffix = ""
		}
		value := CheckResult{Candidate: item, Extension: suffix, Errors: []CheckError{}}
		value.Filename, value.Path = filename, name
		if value.Mime == "" {
			value.Mime = GuessMime(name)
		}
		reject := func(code, msg string) { value.Errors = append(value.Errors, CheckError{Code: code, Message: msg}) }
		switch {
		case err != nil:
			reject("invalid_file_path", "skill file path is invalid")
		case filename != item.Filename && strings.ContainsAny(item.Filename, "/\\"):
			reject("invalid_filename", "filename must not include path separators")
		case suffix == "":
			reject("missing_file_extension", "file extension is required")
		case !suffixPattern.MatchString(suffix):
			reject("invalid_file_extension", "file extension is invalid")
		case existing[name]:
			reject("file_already_exists", "file already exists in the draft")
		case seen[name]:
			reject("duplicate_file_path", "file path is duplicated in this batch")
		}
		seen[name] = true
		result[item.Filename] = value
	}
	return result, nil
}
