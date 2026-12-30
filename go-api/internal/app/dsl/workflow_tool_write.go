package dsl

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

type ToolExport struct {
	Definition domain.PackagedTool
	Content    io.Reader
	Size       int64
}

func (a *agentWriter) writeTool(ctx context.Context, index int, tool ToolExport) (domain.PackagedTool, error) {
	entry := tool.Definition
	if err := ctx.Err(); err != nil {
		return entry, err
	}
	if tool.Size < 0 || tool.Content == nil {
		return entry, ErrPackage
	}
	if tool.Size > a.left {
		return entry, ErrAgentSize
	}
	entry.ID = fmt.Sprintf("w_%06d", index+1)
	entry.Path = entry.ID + ".ifpkg"
	dst, err := a.z.CreateHeader(&zip.FileHeader{Name: entry.Path, Method: zip.Store})
	if err != nil {
		return entry, err
	}
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, digest), io.LimitReader(tool.Content, tool.Size+1))
	if err != nil {
		return entry, err
	}
	if n != tool.Size {
		return entry, ErrPackage
	}
	a.left -= n
	entry.Size, entry.SHA = n, fmt.Sprintf("%x", digest.Sum(nil))
	return entry, nil
}
