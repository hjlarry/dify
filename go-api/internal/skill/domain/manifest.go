package domain

import (
	"archive/zip"
	"bytes"
	"slices"
	"strings"
)

type ManifestFile struct {
	Path string  `json:"path"`
	Mime *string `json:"mime_type"`
	Size int64   `json:"size"`
	Hash string  `json:"hash"`
}

type Manifest struct {
	Files       []ManifestFile `json:"files"`
	Name        string         `json:"name"`
	Display     string         `json:"display_name"`
	Description string         `json:"description"`
}

func (d Draft) readme() (string, error) {
	for _, f := range d.Files {
		if f.Path == Readme && f.Content != nil {
			return *f.Content, nil
		}
	}
	return "", Fail("missing_skill_md", "skill must contain SKILL.md")
}

func (d *Draft) PreparePublish() error {
	text, err := d.readme()
	if err != nil {
		return err
	}
	return d.ResolveMetadata(text)
}

func (s Skill) payload(f File, load func(string) ([]byte, error)) ([]byte, error) {
	if f.Content != nil {
		if f.Path != Readme {
			return []byte(*f.Content), nil
		}
		md, err := s.archiveMarkdown(*f.Content)
		return []byte(md), err
	}
	if f.Tool != nil {
		return load(*f.Tool)
	}
	return nil, Fail("invalid_skill_file", "draft file storage is invalid")
}

// Archive uses a stable order and timestamp. Hashes cover the final member
// bytes, including the synchronized SKILL.md, not the editor's draft text.
func (d Draft) Archive(l Limits, load func(string) ([]byte, error)) ([]byte, Manifest, error) {
	if len(d.Files) > l.Entries {
		return nil, Manifest{}, l.TooMany()
	}
	if _, err := d.readme(); err != nil {
		return nil, Manifest{}, err
	}
	files := slices.Clone(d.Files)
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	m := Manifest{Name: d.Name, Display: d.Display, Description: d.Description}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	left := l.Bytes
	for _, f := range files {
		name, err := Path(f.Path)
		if err != nil {
			return nil, Manifest{}, err
		}
		if name != f.Path {
			return nil, Manifest{}, Fail("invalid_skill_path", "skill file path is invalid")
		}
		if f.Kind == "directory" {
			if _, err = z.Create(name + "/"); err != nil {
				return nil, Manifest{}, err
			}
			continue
		}
		b, err := d.Skill.payload(f, load)
		if err != nil {
			return nil, Manifest{}, err
		}
		left -= int64(len(b))
		if left < 0 {
			return nil, Manifest{}, l.TooLarge()
		}
		w, err := z.Create(name)
		if err != nil {
			return nil, Manifest{}, err
		}
		if _, err = w.Write(b); err != nil {
			return nil, Manifest{}, err
		}
		m.Files = append(m.Files, ManifestFile{Path: name, Mime: f.Mime, Size: int64(len(b)), Hash: Digest(b)})
	}
	if err := z.Close(); err != nil {
		return nil, Manifest{}, err
	}
	return buf.Bytes(), m, nil
}
