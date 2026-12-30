package dsl

import (
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"slices"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

type AppArchive struct {
	DSL    string
	Tools  []domain.PackagedTool
	source *os.File
	Agents map[string]any
	Site   map[string]any
	Assets domain.AppAssets
	ArchiveResources
}

func (l AgentLimits) openPackage(ctx context.Context, r io.ReaderAt, size int64) (packageIndex, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	files, err := indexPackage(archiveSource{ctx, r}, size, l.Bytes, l.Entries)
	if err != nil {
		return nil, nil, err
	}
	header, err := readMember(files["manifest.yaml"], int(l.Document))
	return files, header, err
}

// ReadPackage returns exactly one typed archive. Both readers use the same
// ZIP index and reject extra members before writing any tenant resources.
func (l AgentLimits) ReadPackage(ctx context.Context, r io.ReaderAt, size int64) (*AppArchive, *AgentArchive, error) {
	files, header, err := l.openPackage(ctx, r, size)
	if err != nil {
		return nil, nil, err
	}
	agent, err := l.readRoster(ctx, files, header)
	if err != nil || agent != nil {
		return nil, agent, err
	}
	app, err := l.readApp(ctx, files, header, false)
	return app, nil, err
}

func (l AgentLimits) readApp(ctx context.Context, files packageIndex, header []byte, bundled bool) (*AppArchive, error) {
	var m manifest
	if packageYAML(header, &m) != nil || m.Format != "dify.app" || m.Version != 1 && m.Version != 2 || len(m.Apps) != 1 || len(m.Tools) > 0 && (bundled || m.Version == 1) {
		return nil, ErrPackage
	}
	if len(m.Tools) > l.Tools {
		return nil, ErrAgentSize
	}
	app := m.Apps[0]
	if !app.validPath() || utf8.RuneCountInString(app.Path) > 255 || app.Size < 1 || !packageDigest.MatchString(app.SHA) {
		return nil, ErrPackage
	}
	var b bytes.Buffer
	if err := copyMember(&b, files[app.Path], int64(app.Size), MaxSize, app.SHA); err != nil {
		return nil, err
	}
	p := &AppArchive{ArchiveResources: newResources(files), Assets: domain.AppAssets{Agents: map[string]domain.AgentAssets{}}}
	p.Tools = m.Tools
	p.DSL = b.String()
	var raw map[string]any
	if packageYAML(b.Bytes(), &raw) != nil {
		return nil, ErrPackage
	}
	expected := map[string]bool{"manifest.yaml": true, app.Path: true}
	add := func(group []agentMember, dst *[]domain.AgentAsset) error {
		for _, item := range group {
			if expected[item.Path] || files[item.Path] == nil || p.members[item.ID].ID != "" {
				return ErrPackage
			}
			expected[item.Path] = true
			p.members[item.ID] = item
			*dst = append(*dst, item.AgentAsset)
		}
		return nil
	}
	all := rosterIndex{Icons: m.Icons}
	if add(m.Icons, &p.Assets.Icons) != nil {
		return nil, ErrPackage
	}
	for _, ref := range slices.Sorted(maps.Keys(m.Agents)) {
		group := m.Agents[ref]
		var a domain.AgentAssets
		if add(group.Skills, &a.Skills) != nil || add(group.Files, &a.Files) != nil {
			return nil, ErrPackage
		}
		p.Assets.Agents[ref] = a
		all.Skills = append(all.Skills, group.Skills...)
		all.Files = append(all.Files, group.Files...)
	}
	agents, err := p.Assets.ReadPackages(raw)
	p.Agents = agents
	p.Site, _ = raw["site"].(map[string]any)
	for _, tool := range p.Tools {
		if expected[tool.Path] || files[tool.Path] == nil || p.members[tool.ID].ID != "" {
			return nil, ErrPackage
		}
		expected[tool.Path] = true
	}
	data, _ := raw["app"].(map[string]any)
	if bundled && data["mode"] != "workflow" || (bundled || len(p.Tools) > 0) && !confirmedPackageVersion(raw["version"]) {
		return nil, ErrPackage
	}
	if len(expected) != len(files) || err != nil {
		return nil, ErrPackage
	}
	if err := l.checkMembers(ctx, &p.ArchiveResources, all); err != nil {
		return nil, err
	}
	if len(p.Tools) > 0 {
		if err := l.checkTools(ctx, p); err != nil {
			return nil, err
		}
	}
	return p, nil
}
