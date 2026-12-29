package domain

import (
	"archive/zip"
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// FolderPathError keeps the original part name for the CLI validation detail.
type FolderPathError struct {
	Path, Reason, Message, Other string
}

func (e *FolderPathError) Error() string {
	text := e.Path + ": " + e.Message
	if e.Other != "" {
		text += " (clashes with " + e.Other + ")"
	}
	return text
}

func folderName(raw string) (string, error) {
	name := norm.NFC.String(raw)
	switch {
	case name == "":
		return "", &FolderPathError{raw, "empty", "path is empty", ""}
	case strings.HasPrefix(name, "/"):
		return "", &FolderPathError{raw, "absolute", "path must be relative", ""}
	case strings.IndexFunc(name, func(r rune) bool { return r == '\\' || r < 32 }) >= 0:
		return "", &FolderPathError{raw, "unsafe_character", "path contains a backslash or control character", ""}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return "", &FolderPathError{raw, "unsafe_segment", "path has an empty, '.' or '..' segment", ""}
		}
	}
	return name, nil
}

// PackFolder applies the OpenAPI strict path policy before the more permissive
// ZIP import normalizer runs. Folder uploads use stored (uncompressed) entries.
func PackFolder(files map[string][]byte, l Limits) ([]byte, error) {
	normalized := map[string][]byte{}
	seen := map[string]string{}
	fold := cases.Fold()
	for _, raw := range slices.Sorted(maps.Keys(files)) {
		if junk(raw) {
			continue
		}
		if len(normalized) >= l.Entries {
			return nil, &Failure{Status: 413, Code: "request_entity_too_large", Message: fmt.Sprintf("The skill folder has more than %d files", l.Entries)}
		}
		name, err := folderName(raw)
		if err != nil {
			return nil, err
		}
		key := fold.String(name)
		if prior, exists := seen[key]; exists {
			return nil, &FolderPathError{raw, "case_clash", "path differs from another only by case or Unicode form", prior}
		}
		seen[key] = raw
		normalized[name] = files[raw]
	}
	if len(normalized) == 0 {
		return nil, Fail("skill_package_invalid", "The skill folder has no files")
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	// The original writer uses a 20-byte ZIP64 extra field in each local
	// header, plus the two filenames and the fixed end-of-directory record.
	total := int64(22)
	for _, name := range slices.Sorted(maps.Keys(normalized)) {
		payload := normalized[name]
		total += int64(30 + 20 + 46 + 2*len(name) + len(payload))
		if total > l.Archive {
			return nil, &Failure{Status: 413, Code: "request_entity_too_large", Message: fmt.Sprintf("The skill folder is over %d MiB", l.Archive>>20)}
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(payload); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
