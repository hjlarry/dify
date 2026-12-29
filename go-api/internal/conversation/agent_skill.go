package conversation

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var invalidArchive = identity.Reject(500, "skill_archive_invalid", "Stored config skill archive is invalid.")

func (s *Service) InspectSkill(ctx context.Context, c domain.AgentConfig, name string) (object, error) {
	a, file, err := s.configAsset(ctx, c, "skill", name)
	if err != nil {
		return nil, err
	}
	if file.Size > 50<<20 || file.Size < 0 {
		return nil, invalidArchive
	}
	data, err := s.Workflows.Knowledge.Files.ToolBytes(ctx, file)
	if err != nil {
		return nil, domain.MissingAsset("skill")
	}
	items, doc, err := inspectArchive(ctx, data, a)
	if err != nil {
		return nil, err
	}
	result := domain.AssetItem(a, true)
	result["source"], result["files"], result["skill_md"], result["warnings"] = "config_skill_zip", items, doc, []any{}
	return result, nil
}

// List the archive without extracting anything to disk. Only the root
// SKILL.md is decompressed and its actual length is checked against the ZIP.
func inspectArchive(ctx context.Context, data []byte, a run.AgentAsset) ([]object, object, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) > 5000 {
		return nil, nil, invalidArchive
	}
	paths := map[string]bool{}
	var doc object
	left := uint64(200 << 20)
	for _, member := range reader.File {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		name := strings.TrimSuffix(strings.ReplaceAll(member.Name, "\\", "/"), "/")
		if len(name) > 4096 || strings.Count(name, "/") > 128 || len(paths) > 10000 {
			return nil, nil, invalidArchive
		}
		if !fs.ValidPath(name) || name == "." || strings.IndexFunc(name, func(r rune) bool { return r < 32 }) != -1 {
			return nil, nil, identity.Reject(400, "config_skill_file_invalid", "Config skill file path is invalid.")
		}
		if member.UncompressedSize64 > left || member.Mode()&fs.ModeSymlink != 0 {
			return nil, nil, invalidArchive
		}
		left -= member.UncompressedSize64
		dir := member.FileInfo().IsDir()
		if prior, seen := paths[name]; seen && (!dir || !prior) {
			return nil, nil, invalidArchive
		}
		paths[name] = dir
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if isDir, seen := paths[parent]; seen {
				if !isDir {
					return nil, nil, invalidArchive
				}
				break
			}
			paths[parent] = true
		}
		if name == "SKILL.md" && !dir {
			doc, err = skillPreview(member, a)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	if doc == nil {
		return nil, nil, invalidArchive
	}
	files := make([]object, 0, len(paths))
	for name, dir := range paths {
		kind := "file"
		if dir {
			kind = "directory"
		}
		files = append(files, object{"path": name, "name": path.Base(name), "type": kind, "previewable": !dir, "downloadable": !dir})
	}
	slices.SortFunc(files, func(a, b object) int { return strings.Compare(a["path"].(string), b["path"].(string)) })
	return files, doc, nil
}

func skillPreview(f *zip.File, a run.AgentAsset) (object, error) {
	const maxDoc = 1 << 20
	const preview = 64 << 10
	if f.UncompressedSize64 > maxDoc {
		return nil, invalidArchive
	}
	rd, err := f.Open()
	if err != nil {
		return nil, invalidArchive
	}
	raw, err := io.ReadAll(io.LimitReader(rd, maxDoc+1))
	rd.Close()
	if err != nil || len(raw) > maxDoc || uint64(len(raw)) != f.UncompressedSize64 {
		return nil, invalidArchive
	}
	if a.WorkspaceSkillID != "" {
		b := skill.Binding{Name: a.Name, Description: a.Description, Display: a.DisplayName}
		raw = []byte(b.PreviewMarkdown(string(raw)))
	}
	sample := raw[:min(preview, len(raw))]
	truncated := len(raw) > preview
	if truncated && !utf8.Valid(sample) {
		sample = sample[:len(sample)-3]
	}
	if !utf8.Valid(sample) || bytes.IndexByte(sample, 0) >= 0 {
		return nil, invalidArchive
	}
	return object{"path": "SKILL.md", "size": len(raw), "truncated": truncated, "binary": false, "text": string(sample)}, nil
}
