package domain

import (
	"archive/zip"
	"bytes"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Package keeps binary bodies separate from draft metadata until storage has
// assigned tool file IDs. No archive entry is extracted onto the filesystem.
type Package struct {
	Draft
	Payloads map[string][]byte
}

func invalidZip() error { return Fail("invalid_skill_package", "skill package must be a valid zip") }

type entry struct {
	name string
	file *zip.File
}

func entries(data []byte, l Limits) ([]entry, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, invalidZip()
	}
	if len(z.File) > l.Entries {
		return nil, l.TooMany()
	}
	left := l.Bytes
	out := make([]entry, 0, len(z.File))
	for _, f := range z.File {
		if f.UncompressedSize64 > uint64(left) {
			return nil, l.TooLarge()
		}
		left -= int64(f.UncompressedSize64)
		if f.UncompressedSize64 > 0 && f.CompressedSize64 == 0 || (!f.Mode().IsRegular() && !f.Mode().IsDir()) || f.Flags&1 != 0 {
			return nil, Fail("invalid_skill_package", "skill package has invalid ZIP metadata")
		}
		if !utf8.ValidString(f.Name) {
			return nil, invalidZip()
		}
		name, err := Path(f.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, entry{name, f})
	}
	slices.SortStableFunc(out, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

func (e entry) read() (File, []byte, error) {
	if e.file.Mode().IsDir() {
		return directory(e.name), nil, nil
	}
	r, err := e.file.Open()
	if err != nil {
		return File{}, nil, invalidZip()
	}
	defer r.Close()
	size := int64(e.file.UncompressedSize64)
	payload, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil || int64(len(payload)) != size {
		return File{}, nil, invalidZip()
	}
	mime := GuessMime(e.name)
	// PostgreSQL text cannot store embedded NULs, even in otherwise valid UTF-8.
	if utf8.Valid(payload) && bytes.IndexByte(payload, 0) < 0 {
		return TextFile(e.name, mime, string(payload)), nil, nil
	}
	hash, storage := Digest(payload), "tool_file"
	return File{Path: e.name, Kind: "file", Storage: &storage, Mime: &mime, Hash: &hash, Size: &size}, payload, nil
}

func junk(name string) bool {
	switch path.Base(name) {
	case ".DS_Store", "Thumbs.db", "desktop.ini":
		return true
	}
	return strings.Contains("/"+name+"/", "/__MACOSX/")
}

func rootPrefix(files []entry) (string, error) {
	roots := map[string]bool{}
	for _, e := range files {
		if e.file.Mode().IsDir() || junk(e.name) {
			continue
		}
		if e.name == Readme {
			return "", nil
		}
		if strings.Count(e.name, "/") == 1 && path.Base(e.name) == Readme {
			root := path.Dir(e.name) + "/"
			roots[root] = true
		}
	}
	if len(roots) == 1 {
		for prefix := range roots {
			return prefix, nil
		}
	}
	return "", Fail("missing_skill_md", "Skill package must contain SKILL.md")
}

// ReadPackage accepts a SKILL.md at the root or in a single wrapper directory.
// The entry and byte limits apply before filtering out unrelated paths.
func ReadPackage(data []byte, l Limits) (Package, error) {
	if int64(len(data)) > l.Archive {
		return Package{}, l.ArchiveTooLarge()
	}
	files, err := entries(data, l)
	if err != nil {
		return Package{}, err
	}
	prefix, err := rootPrefix(files)
	if err != nil {
		return Package{}, err
	}
	p := Package{Payloads: make(map[string][]byte)}
	p.Skill = Skill{ID: uuid.NewString(), Icon: "📄", Visibility: "workspace", Tags: []string{}, Manual: true}
	seen := map[string]bool{}
	for _, e := range files {
		if junk(e.name) || !strings.HasPrefix(e.name, prefix) {
			continue
		}
		e.name = strings.TrimPrefix(e.name, prefix)
		if seen[e.name] {
			return Package{}, Fail("duplicate_file_path", "duplicate skill file path: "+e.name)
		}
		seen[e.name] = true
		f, blob, err := e.read()
		if err != nil {
			return Package{}, err
		}
		if f.Path == Readme {
			if f.Content == nil {
				return Package{}, Fail("invalid_skill_md", "SKILL.md must be UTF-8 text")
			}
			text := strings.ReplaceAll(strings.ReplaceAll(*f.Content, "\r\n", "\n"), "\r", "\n")
			h, err := parse(text)
			if err != nil {
				return Package{}, err
			}
			if err = p.resolve(h); err != nil {
				return Package{}, err
			}
			p.Display = h.override()
			if p.Display == "" {
				words := strings.Split(p.Name, "-")
				for i, w := range words {
					if w != "" {
						words[i] = strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
					}
				}
				p.Display = truncate(strings.Join(words, " "), 128)
			}
			f = TextFile(Readme, *f.Mime, text)
		}
		if blob != nil {
			p.Payloads[f.Path] = blob
		}
		p.Files = append(p.Files, f)
	}
	return p, nil
}

// Published snapshots keep their exact stored paths and hashes. An optional
// path limits decompression to just the file being previewed or downloaded.
func VersionFiles(data []byte, l Limits, want string) (Package, error) {
	entries, err := entries(data, l)
	if err != nil {
		return Package{}, err
	}
	p := Package{Payloads: make(map[string][]byte)}
	p.Files = []File{}
	for _, e := range entries {
		if e.file.Mode().IsDir() || want != "" && e.name != want {
			continue
		}
		f, b, err := e.read()
		if err != nil {
			return Package{}, err
		}
		if b != nil && want != "" {
			p.Payloads[f.Path] = b
		}
		p.Files = append(p.Files, f)
		if want != "" {
			break
		}
	}
	return p, nil
}
