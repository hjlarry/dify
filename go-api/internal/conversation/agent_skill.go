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

func skillEntries(ctx context.Context, data []byte) (map[string]*zip.File, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) > 5000 {
		return nil, invalidArchive
	}
	entries := map[string]*zip.File{}
	left := uint64(200 << 20)
	for _, member := range reader.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(strings.ReplaceAll(member.Name, "\\", "/"), "/")
		if len(name) > 4096 || strings.Count(name, "/") > 128 || len(entries) > 10000 {
			return nil, invalidArchive
		}
		if !validSkillPath(name) {
			return nil, badSkillPath
		}
		if member.UncompressedSize64 > left || member.Mode()&fs.ModeSymlink != 0 {
			return nil, invalidArchive
		}
		left -= member.UncompressedSize64
		dir := member.FileInfo().IsDir()
		if prior, exists := entries[name]; exists && (!dir || prior != nil) {
			return nil, invalidArchive
		}
		if dir {
			entries[name] = nil
		} else {
			entries[name] = member
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if file, exists := entries[parent]; exists {
				if file != nil {
					return nil, invalidArchive
				}
				break
			}
			entries[parent] = nil
		}
	}
	return entries, nil
}

var badSkillPath = identity.Reject(400, "config_skill_file_invalid", "Config skill file path is invalid.")

func validSkillPath(name string) bool {
	return fs.ValidPath(name) && name != "." && strings.IndexFunc(name, func(r rune) bool { return r < 32 }) == -1
}

func inspectArchive(ctx context.Context, data []byte, a run.AgentAsset) ([]object, object, error) {
	entries, err := skillEntries(ctx, data)
	if err != nil {
		return nil, nil, err
	}
	md := entries["SKILL.md"]
	if md == nil {
		return nil, nil, invalidArchive
	}
	doc, err := skillPreview(md, a)
	if err != nil {
		return nil, nil, err
	}
	files := make([]object, 0, len(entries))
	for name, member := range entries {
		dir := member == nil
		kind := "file"
		if dir {
			kind = "directory"
		}
		files = append(files, object{"path": name, "name": path.Base(name), "type": kind, "previewable": !dir, "downloadable": !dir})
	}
	slices.SortFunc(files, func(a, b object) int { return strings.Compare(a["path"].(string), b["path"].(string)) })
	return files, doc, nil
}

func readMember(f *zip.File, limit uint64) ([]byte, error) {
	if f.UncompressedSize64 > limit {
		return nil, invalidArchive
	}
	rd, err := f.Open()
	if err != nil {
		return nil, invalidArchive
	}
	defer func() { _ = rd.Close() }()
	raw, err := io.ReadAll(io.LimitReader(rd, int64(f.UncompressedSize64)+1))
	if err != nil || uint64(len(raw)) != f.UncompressedSize64 {
		return nil, invalidArchive
	}
	return raw, nil
}

func skillPreview(f *zip.File, a run.AgentAsset) (object, error) {
	raw, err := readMember(f, 1<<20)
	if err != nil {
		return nil, err
	}
	if a.WorkspaceSkillID != "" {
		b := skill.Binding{Name: a.Name, Description: a.Description, Display: a.DisplayName}
		raw = []byte(b.PreviewMarkdown(string(raw)))
	}
	out := AssetPreview("path", "SKILL.md", len(raw), raw)
	if out["binary"] == true {
		return nil, invalidArchive
	}
	return out, nil
}

// Console and runtime previews share the byte limit and UTF-8 policy.
func AssetPreview(field, name string, size any, raw []byte) map[string]any {
	const preview = 64 << 10
	sample := raw[:min(preview, len(raw))]
	truncated := len(raw) > preview
	binary := bytes.IndexByte(sample, 0) >= 0
	if truncated && !utf8.Valid(sample) {
		sample = sample[:len(sample)-3]
	}
	binary = binary || !utf8.Valid(sample)
	var text any
	if !binary {
		text = string(sample)
	}
	return object{field: name, "size": size, "truncated": truncated, "binary": binary, "text": text}
}

func (s *Service) SkillMember(ctx context.Context, c domain.AgentConfig, name, requested string) (string, []byte, error) {
	a, err := c.Asset("skill", name)
	if err != nil {
		return "", nil, err
	}
	p := strings.Trim(strings.ReplaceAll(requested, "\\", "/"), "/")
	if !validSkillPath(p) {
		return "", nil, badSkillPath
	}
	u, err := s.assetUpload(ctx, c.Tenant, "skill", a)
	if err != nil {
		return "", nil, err
	}
	if u.Size < 0 || u.Size > 50<<20 {
		return "", nil, invalidArchive
	}
	raw, err := s.Workflows.Knowledge.Files.ToolBytes(ctx, u)
	if err != nil {
		return "", nil, domain.MissingAsset("skill")
	}
	entries, err := skillEntries(ctx, raw)
	if err != nil {
		return "", nil, err
	}
	member := entries[p]
	if member == nil {
		return "", nil, identity.Reject(404, "config_skill_file_not_found", "config skill file not found")
	}
	payload, err := readMember(member, 200<<20)
	return p, payload, err
}

func (s *Service) PreviewConfigFile(ctx context.Context, c domain.AgentConfig, name string) (map[string]any, error) {
	a, u, err := s.configAsset(ctx, c, "file", name)
	if err != nil {
		return nil, err
	}
	files := s.Workflows.Knowledge.Files
	var data []byte
	if a.Kind == "tool_file" {
		data, err = files.ToolBytes(ctx, u)
	} else {
		data, err = files.Bytes(ctx, u)
	}
	if err != nil {
		return nil, domain.MissingAsset("file")
	}
	if u.Name != "" {
		name = u.Name
	}
	return AssetPreview("name", name, a.Size, data), nil
}
