package usecase

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// SpaceGateway prepares bounded, one-operation plans for the authenticated
// Agent Stub. Only the deployment chooses the service address and issuer.
type SpaceGateway struct {
	base  string
	issue domain.IssueSpace
	image domain.SpaceImage
}

func NewSpaceGateway(base string, issue domain.IssueSpace, image domain.SpaceImage) (*SpaceGateway, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" || issue == nil {
		return nil, domain.ErrSpaceDisabled
	}
	return &SpaceGateway{base: strings.TrimRight(base, "/"), issue: issue, image: image}, nil
}

type spaceRoute struct {
	operation, method, path string
	maxBytes                int
}

var spaceRoutes = map[string]spaceRoute{
	"capabilities": {"getSettings", "GET", "/product-settings", 256 << 10},
	"search":       {"retrieveEvidence", "POST", "/retrieval-tests", 4 << 20},
	"ls":           {domain.FileOperation("ls"), "GET", "/fs/ls", 1 << 20},
	"tree":         {domain.FileOperation("tree"), "GET", "/fs/tree", 1 << 20},
	"find":         {domain.FileOperation("find"), "GET", "/fs/find", 1 << 20},
	"grep":         {domain.FileOperation("grep"), "GET", "/fs/grep", 1 << 20},
	"cat":          {domain.FileOperation("cat"), "GET", "/fs/cat", 1 << 20},
	"stat":         {domain.FileOperation("stat"), "GET", "/fs/stat", 256 << 10},
	"diff":         {domain.FileOperation("diff"), "GET", "/fs/diff", 1 << 20},
	"open":         {"openNodeKnowledgeFs", "GET", "/fs/open_node", 1 << 20},
	"images":       {"getDocumentMultimodalManifest", "GET", "/documents/{documentId}/multimodal", 4 << 20},
	"image":        {"getDocumentMultimodalAsset", "GET", "/documents/{documentId}/multimodal/{itemId}/asset", 4 << 20},
}

func (g *SpaceGateway) grant(ctx context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
	if g == nil || g.issue == nil {
		return domain.SpaceGrant{}, domain.ErrSpaceDisabled
	}
	if !a.Valid() {
		return domain.SpaceGrant{}, domain.ErrSpaceDenied
	}
	v, err := g.issue(ctx, a)
	if err != nil {
		return domain.SpaceGrant{}, err
	}
	if !v.ValidFor(a) {
		return domain.SpaceGrant{}, domain.ErrSpaceDenied
	}
	return v, nil
}

func (g *SpaceGateway) Prepare(ctx context.Context, p domain.SpacePrincipal, bindings []domain.SpaceBinding, c domain.SpaceCommand, ref *domain.SpaceCitation, vision bool) (domain.Object, error) {
	if !c.Valid() || ref != nil && !ref.Valid() || len(bindings) == 0 || len(bindings) > 10 {
		return nil, domain.ErrSpaceRequest
	}
	if g == nil {
		return nil, domain.ErrSpaceDisabled
	}
	if c.Name == "spaces" {
		list := make([]domain.Object, 0, len(bindings))
		for _, b := range bindings {
			_, err := g.grant(ctx, domain.SpaceAccess{SpacePrincipal: p, Control: b.Control, Operation: "listKnowledgeFs"})
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			row := domain.Object{"id": b.ID, "name": b.Name, "available": err == nil}
			if err == nil {
				row["description"] = b.Description
			}
			list = append(list, row)
		}
		return domain.Object{"operation": "spaces", "method": "GET", "headers": domain.Object{}, "query": domain.Object{}, "response_kind": "local", "data": domain.Object{"spaces": list}, "max_response_bytes": 1 << 20}, nil
	}
	for _, b := range bindings {
		if c.Space != b.Name && c.Space != b.ID {
			continue
		}
		if c.Receipt != "" && (ref == nil || c.Receipt != ref.ID || b.Control != ref.Control) {
			return nil, identity.Reject(404, "KNOWLEDGE_RECEIPT_INVALID", "Evidence receipt is unavailable for this Agent Knowledge Base.")
		}
		if c.Name == "image" && !vision {
			return nil, identity.Reject(400, "KNOWLEDGE_VISION_UNSUPPORTED", "This Agent model cannot consume images. Use image captions.")
		}
		return g.remote(ctx, p, b, c, ref)
	}
	return nil, identity.Reject(403, "KNOWLEDGE_SPACE_NOT_BOUND", "Choose a bound Agent Knowledge Base.")
}

func (g *SpaceGateway) remote(ctx context.Context, p domain.SpacePrincipal, b domain.SpaceBinding, c domain.SpaceCommand, ref *domain.SpaceCitation) (domain.Object, error) {
	route := spaceRoutes[c.Name]
	a := domain.SpaceAccess{SpacePrincipal: p, Control: b.Control, Operation: route.operation}
	if c.Name == "image" || c.Name == "images" {
		a.Resource = ref.Document
	}
	grant, err := g.grant(ctx, a)
	if err != nil {
		return nil, err
	}
	endpoint := g.base + "/knowledge-spaces/" + url.PathEscape(grant.Space) + strings.NewReplacer("{documentId}", url.PathEscape(a.Resource), "{itemId}", url.PathEscape(c.Item)).Replace(route.path)
	headers := map[string]string{"Authorization": "Bearer " + grant.Token, "X-Trace-Id": grant.Trace, "Accept-Encoding": "identity"}
	q := map[string]string{}
	out := domain.Object{"operation": route.operation, "url": endpoint, "method": route.method, "headers": headers, "query": q, "binding": b, "trace_id": grant.Trace, "response_kind": "json", "max_response_bytes": route.maxBytes}
	if grant.Fingerprint != "" {
		out["authorization_fingerprint"] = grant.Fingerprint
	}
	switch c.Name {
	case "search":
		body := domain.Object{"query": c.Query, "queryId": c.ID, "includeText": true, "mode": "fast"}
		if len(c.Images) > 0 {
			if g.image == nil {
				return nil, domain.ErrSpaceDisabled
			}
			var list []domain.QueryImage
			for _, id := range c.Images {
				v, err := g.image(ctx, p, id)
				if err != nil || v.Upload != id {
					return nil, domain.ErrSpaceRequest
				}
				list = append(list, v)
			}
			images, header, err := domain.SpaceImages(list, p.Channel == "interactive")
			if err == domain.ErrRetrieval {
				return nil, domain.ErrSpaceRequest
			}
			if err != nil {
				return nil, err
			}
			body["queryImages"] = images
			if header != "" {
				headers[domain.ImageGrantHeader] = header
			}
		}
		out["payload"] = body
	case "ls", "tree", "find", "grep", "cat", "stat":
		q["path"] = c.Path
		if c.Name != "stat" {
			q["limit"] = strconv.Itoa(c.Limit)
			if c.Cursor != "" {
				q["cursor"] = c.Cursor
			}
		}
		switch c.Name {
		case "tree":
			q["depth"] = strconv.Itoa(c.Depth)
		case "find":
			q["nameContains"] = c.Query
		case "grep":
			q["q"], q["timeoutMs"] = c.Query, "5000"
		}
	case "diff":
		q["oldPath"], q["newPath"], q["mode"] = c.Old, c.New, "line"
	case "open":
		q["nodeId"] = c.Node
		if c.Receipt != "" {
			q["nodeId"] = ref.Node
		}
	case "image":
		out["response_kind"] = "image"
		q["variant"], q["expectedArtifactHash"] = "thumbnail", ref.Hash
	}
	return out, nil
}

// CaptureInvestigation reconstructs the capability on each delivery. A
// previous report's evidence must never cross an authorization revision.
func (s *Service) CaptureInvestigation(ctx context.Context, p domain.SpacePrincipal, control string, report domain.SpaceReport) error {
	if s.SendInvestigation == nil {
		return domain.ErrSpaceDisabled
	}
	if !report.Valid(control) {
		return domain.ErrInvalidReport
	}
	g, err := s.Spaces.grant(ctx, domain.SpaceAccess{SpacePrincipal: p, Control: control, Operation: "captureAgentKnowledgeInvestigation"})
	if err != nil {
		return err
	}
	for _, a := range report.Attempts {
		if a.Outcome != "error" && (a.Fingerprint == nil || *a.Fingerprint != g.Fingerprint) {
			return domain.ErrReportRevoked
		}
	}
	return s.SendInvestigation(ctx, g, report)
}
