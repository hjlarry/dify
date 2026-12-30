package dsl

import (
	"archive/zip"
	"context"
	"io"
	"maps"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// WriteAppPackage writes the workflow and its per-Agent resources with
// global member IDs. The caller owns the destination and open storage.
func (l AgentLimits) WriteAppPackage(ctx context.Context, dst io.Writer, doc domain.Document, assets domain.AppAssets, source AssetSource, tools ...ToolExport) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if assets.Validate(doc) != nil {
		return ErrPackage
	}
	raw, err := Encode(doc)
	if err != nil {
		return err
	}
	count := 2 + len(assets.Icons) + len(tools)
	for _, g := range assets.Agents {
		count += len(g.Skills) + len(g.Files)
	}
	if len(tools) > l.Tools || count > l.Entries || int64(len(raw)) > l.Bytes || len(raw) > MaxSize {
		return ErrAgentSize
	}
	a := agentWriter{z: zip.NewWriter(&packageWriter{dst: dst, left: l.Bytes}), source: source, limits: l, left: l.Bytes - int64(len(raw)), nested: l.Bytes}
	idx := manifest{Format: "dify.app", Version: 2, Apps: []entry{describe("app.yaml", raw)}, Agents: map[string]agentGroup{}}
	for _, ref := range slices.Sorted(maps.Keys(assets.Agents)) {
		items := assets.Agents[ref]
		var group agentGroup
		group.Skills, err = a.writeAssets(ctx, items.Skills, l.Skill.Archive)
		if err != nil {
			return err
		}
		group.Files, err = a.writeAssets(ctx, items.Files, l.Bytes)
		if err != nil {
			return err
		}
		idx.Agents[ref] = group
	}
	idx.Icons, err = a.writeAssets(ctx, assets.Icons, l.Image)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, t := range tools {
		if seen[t.Definition.ProviderID] {
			return ErrPackage
		}
		seen[t.Definition.ProviderID] = true
		entry, err := a.writeTool(ctx, i, t)
		if err != nil {
			return err
		}
		idx.Tools = append(idx.Tools, entry)
	}
	return a.finish(ctx, raw, idx)
}
