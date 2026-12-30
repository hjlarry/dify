package dsl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

var packageDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (m *agentMember) UnmarshalJSON(raw []byte) error {
	type member agentMember
	item := member{Size: -1}
	if err := json.Unmarshal(raw, &item); err != nil || item.Size < 0 || !packageDigest.MatchString(item.SHA) {
		return ErrPackage
	}
	*m = agentMember(item)
	return nil
}

// AgentArchive holds only validated metadata and references into the caller's
// open archive. A damaged skill is reported separately and cannot be copied.
type AgentArchive struct {
	Document domain.AgentDocument
	Assets   domain.AgentAssets
	ArchiveResources
}

// ArchiveResources borrows the seekable archive for the life of the request.
type ArchiveResources struct {
	InvalidSkills map[string]string
	files         packageIndex
	members       map[string]agentMember
}

func newResources(files packageIndex) ArchiveResources {
	return ArchiveResources{files: files, members: map[string]agentMember{}, InvalidSkills: map[string]string{}}
}
func (p *ArchiveResources) ResourceInfo(id string) (size int64, digest string) {
	item := p.members[id]
	return item.Size, item.SHA
}

func (p *ArchiveResources) CopyAsset(dst io.Writer, id string) error {
	item, exists := p.members[id]
	if !exists || p.InvalidSkills[id] != "" {
		return ErrPackage
	}
	return copyMember(dst, p.files[item.Path], item.Size, item.Size, item.SHA)
}

type archiveSource struct {
	ctx   context.Context
	input io.ReaderAt
}

func (s archiveSource) ReadAt(b []byte, off int64) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.input.ReadAt(b, off)
}

// ReadAgentPackage returns nil for ordinary App packages. Only a single
// roster App may be imported. An optional signature is size checked but
// conveys no trust or permission to the importer.
func (l AgentLimits) ReadAgentPackage(ctx context.Context, input io.ReaderAt, size int64) (*AgentArchive, error) {
	files, header, err := l.openPackage(ctx, input, size)
	if err != nil {
		return nil, err
	}
	return l.readRoster(ctx, files, header)
}

func (l AgentLimits) readRoster(ctx context.Context, files packageIndex, header []byte) (*AgentArchive, error) {
	var err error
	var index rosterIndex
	if packageYAML(header, &index) != nil {
		return nil, ErrPackage
	}
	if index.Format == "dify.app" {
		return nil, nil
	}
	if index.Format != rosterFormat || index.Version != 1 || len(index.Apps) != 1 {
		return nil, ErrPackage
	}
	app := index.Apps[0]
	if !app.validPath() || utf8.RuneCountInString(app.Path) > 255 || app.Size < 1 || !packageDigest.MatchString(app.SHA) {
		return nil, ErrPackage
	}
	var b bytes.Buffer
	if err = copyMember(&b, files[app.Path], int64(app.Size), l.Document, app.SHA); err != nil {
		return nil, err
	}
	var raw map[string]any
	if packageYAML(b.Bytes(), &raw) != nil {
		return nil, ErrPackage
	}
	doc, err := domain.ParseAgentDocument(raw)
	if err != nil {
		return nil, ErrPackage
	}
	result := domain.NewImport("")
	if result.CheckVersion(doc.Version, false) != nil || result.Status == "pending" {
		return nil, ErrPackage
	}
	p := &AgentArchive{Document: doc, ArchiveResources: newResources(files)}
	expected := map[string]bool{"manifest.yaml": true, app.Path: true}
	if sig := files["signature.sig"]; sig != nil {
		if err = copyMember(io.Discard, sig, int64(sig.UncompressedSize64), 64<<10, ""); err != nil {
			return nil, err
		}
		expected["signature.sig"] = true
	}
	for _, group := range []struct {
		items []agentMember
		refs  *[]domain.AgentAsset
	}{
		{index.Skills, &p.Assets.Skills}, {index.Files, &p.Assets.Files}, {index.Icons, &p.Assets.Icons},
	} {
		for _, item := range group.items {
			if expected[item.Path] || files[item.Path] == nil {
				return nil, ErrPackage
			}
			expected[item.Path] = true
			p.members[item.ID] = item
			*group.refs = append(*group.refs, item.AgentAsset)
		}
	}
	pkg := doc.Packages[doc.Agent.PackageRef]
	if len(expected) != len(files) || p.Assets.Validate(pkg) != nil || p.Assets.ValidateIcons(doc.App, doc.Site, pkg.Metadata) != nil {
		return nil, ErrPackage
	}
	if err = l.checkMembers(ctx, &p.ArchiveResources, index); err != nil {
		return nil, err
	}
	return p, nil
}

func (l AgentLimits) checkMembers(ctx context.Context, p *ArchiveResources, index rosterIndex) error {
	remaining := l.Bytes
	for _, member := range index.Skills {
		if err := ctx.Err(); err != nil {
			return err
		}
		var b bytes.Buffer
		err := copyMember(&b, p.files[member.Path], member.Size, l.Skill.Archive, "")
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, ErrAgentSize) {
				return err
			}
			p.InvalidSkills[member.ID] = "archive_integrity_failed"
			continue
		}
		if describe(member.Path, b.Bytes()).SHA != member.SHA {
			p.InvalidSkills[member.ID] = "checksum_mismatch"
			continue
		}
		name, expanded, err := l.Skill.InspectAgentArchive(b.Bytes(), member.Path)
		if err != nil {
			var failure *skill.Failure
			if !errors.As(err, &failure) {
				return ErrPackage
			}
			p.InvalidSkills[member.ID] = failure.Code
			continue
		}
		if expanded > remaining {
			return ErrAgentSize
		}
		remaining -= expanded
		if name != member.Name {
			p.InvalidSkills[member.ID] = "skill_name_mismatch"
		}
	}
	for _, icon := range index.Icons {
		if icon.Size > l.Image {
			return ErrAgentSize
		}
	}
	for _, items := range [][]agentMember{index.Files, index.Icons} {
		for _, entry := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := p.CopyAsset(io.Discard, entry.ID); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
