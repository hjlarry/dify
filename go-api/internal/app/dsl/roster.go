package dsl

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

const rosterFormat = "dify.roster-agent"

type AgentLimits struct {
	Bytes, Document, Image int64
	Entries, Tools         int
	Skill                  skill.Limits
}

type AssetSource interface {
	Stream(context.Context, string) (io.ReadCloser, int64, error)
}

type agentMember struct {
	domain.AgentAsset
	Size int64  `json:"size"`
	SHA  string `json:"sha256"`
}

type rosterIndex struct {
	Format  string        `json:"format"`
	Version int           `json:"format_version"`
	Apps    []entry       `json:"apps"`
	Skills  []agentMember `json:"skills"`
	Files   []agentMember `json:"files"`
	Icons   []agentMember `json:"icons,omitempty"`
}

var ErrAgentSize = errtext.New("Roster Agent package exceeds the size limit")

// Limit the entire archive including central directory and ZIP headers.
type packageWriter struct {
	dst  io.Writer
	left int64
}

func (w *packageWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.left {
		return 0, ErrAgentSize
	}
	n, err := w.dst.Write(p)
	w.left -= int64(n)
	return n, err
}

type agentWriter struct {
	z            *zip.Writer
	source       AssetSource
	limits       AgentLimits
	left, nested int64
}

// WriteAgentPackage keeps each skill archive verbatim, and streams regular
// files directly into a stored member. Publish the result only after Close
// has written the complete central directory within the size budget.
func (l AgentLimits) WriteAgentPackage(ctx context.Context, dst io.Writer, doc domain.AgentDocument, assets domain.AgentAssets, source AssetSource) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pkg, err := doc.Package()
	if err != nil || assets.Validate(pkg) != nil || assets.ValidateIcons(doc.App, doc.Site, pkg.Metadata) != nil {
		return ErrPackage
	}
	if len(assets.Skills)+len(assets.Files)+len(assets.Icons)+2 > l.Entries {
		return ErrAgentSize
	}
	raw, err := Encode(doc)
	if err != nil {
		return err
	}
	if int64(len(raw)) > l.Document || int64(len(raw)) > l.Bytes {
		return ErrAgentSize
	}
	a := agentWriter{z: zip.NewWriter(&packageWriter{dst: dst, left: l.Bytes}), source: source, limits: l, left: l.Bytes - int64(len(raw)), nested: l.Bytes}
	idx := rosterIndex{Format: rosterFormat, Version: 1, Apps: []entry{describe("app.yaml", raw)}}
	if idx.Skills, err = a.writeAssets(ctx, assets.Skills, l.Skill.Archive); err != nil {
		return err
	}
	if idx.Files, err = a.writeAssets(ctx, assets.Files, l.Bytes); err != nil {
		return err
	}
	if idx.Icons, err = a.writeAssets(ctx, assets.Icons, l.Image); err != nil {
		return err
	}
	return a.finish(ctx, raw, idx)
}

func (a *agentWriter) finish(ctx context.Context, raw []byte, idx any) error {
	header, err := Encode(idx)
	if err != nil {
		return err
	}
	if int64(len(header)) > a.limits.Document || int64(len(header)) > a.left {
		return ErrAgentSize
	}
	for _, file := range []struct {
		path string
		body []byte
	}{{"app.yaml", raw}, {"manifest.yaml", header}} {
		w, err := a.z.CreateHeader(&zip.FileHeader{Name: file.path, Method: zip.Store})
		if err != nil {
			return err
		}
		if _, err = w.Write(file.body); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return a.z.Close()
}

func (a *agentWriter) writeAssets(ctx context.Context, items []domain.AgentAsset, limit int64) ([]agentMember, error) {
	group := make([]agentMember, 0, len(items))
	for _, item := range items {
		member, err := a.writeAsset(ctx, item, min(limit, a.left))
		if err != nil {
			return nil, err
		}
		a.left -= member.Size
		group = append(group, member)
	}
	return group, nil
}

func (a *agentWriter) writeAsset(ctx context.Context, item domain.AgentAsset, limit int64) (agentMember, error) {
	var empty agentMember
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if item.Key == "" || a.source == nil {
		return empty, ErrPackage
	}
	r, size, err := a.source.Stream(ctx, item.Key)
	if err != nil {
		return empty, err
	}
	defer func() { _ = r.Close() }()
	if size > limit {
		return empty, ErrAgentSize
	}
	w, err := a.z.CreateHeader(&zip.FileHeader{Name: item.Path, Method: zip.Store})
	if err != nil {
		return empty, err
	}
	h := sha256.New()
	var skillData bytes.Buffer
	target := io.MultiWriter(h, w)
	if item.Scope != "" {
		target = io.MultiWriter(target, &skillData)
	}
	n, err := io.Copy(target, io.LimitReader(r, limit+1))
	if err != nil {
		return empty, err
	}
	if n > limit {
		return empty, ErrAgentSize
	}
	if size >= 0 && n != size {
		return empty, ErrPackage
	}
	if item.Scope != "" {
		name, expanded, err := a.limits.Skill.InspectAgentArchive(skillData.Bytes(), item.Path)
		if err != nil || name != item.Name {
			return empty, domain.Invalid(fmt.Sprintf("Roster Agent package contains unusable Skill '%s'", item.Name))
		}
		if expanded > a.nested {
			return empty, ErrAgentSize
		}
		a.nested -= expanded
	}
	return agentMember{AgentAsset: item, Size: n, SHA: fmt.Sprintf("%x", h.Sum(nil))}, nil
}
