package domain

import (
	"strings"
	"unicode/utf8"
)

var (
	ErrVersion     = &Failure{Status: 404, Code: "skill_version_not_found", Message: "skill version not found"}
	ErrUnpublished = &Failure{Status: 404, Code: "skill_not_published", Message: "skill is not published"}
)

type VersionEdit struct {
	Name string `json:"version_name"`
	Note string `json:"publish_note"`
}

func (v *VersionEdit) Normalize() error {
	if utf8.RuneCountInString(v.Name) > 128 || utf8.RuneCountInString(v.Note) > 1024 || strings.ContainsRune(v.Name, 0) || strings.ContainsRune(v.Note, 0) {
		return Fail("invalid_request", "Invalid skill version.")
	}
	v.Name = strings.TrimSpace(v.Name)
	return nil
}

type Version struct {
	ID      string `json:"id"`
	SkillID string `json:"skill_id"`
	Number  int32  `json:"version_number"`
	VersionEdit
	Hash          string  `json:"hash_code"`
	Size          int64   `json:"archive_size"`
	Publisher     *string `json:"published_by"`
	PublisherName *string `json:"published_by_name"`
	Latest        bool    `json:"is_latest"`
	Created       int64   `json:"created_at"`
}
type VersionDetail struct {
	Version
	Files []File `json:"files"`
}
