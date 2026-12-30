package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// A nil query requests a Console capability without an admitted body.
// A full query is validated before issuance and images are consumed only
// after authorization, using the identity attached to this grant.
func (s *Service) AdmitStream(ctx context.Context, t ProductTarget, task string, query domain.Object) (domain.SpaceGrant, domain.Object, error) {
	var empty domain.SpaceGrant
	if task != "" {
		if t.Channel != "interactive" || query != nil {
			return empty, nil, domain.ErrProductRequest
		}
		g, err := s.productGrant(ctx, t, "streamResearchTask", task)
		return g, nil, err
	}
	var body domain.Object
	if query != nil {
		input, err := productPayload("QueryCreatePayload", query)
		if err != nil {
			return empty, nil, productValidation("QueryCreatePayload", query)
		}
		body = input
	} else if t.Channel != "interactive" {
		return empty, nil, domain.ErrProductRequest
	}
	g, err := s.productGrant(ctx, t, "createQuery", "")
	if err != nil {
		return empty, nil, err
	}
	if body != nil {
		if err = s.checkQueryImages(ctx, t, body, true); err != nil {
			return empty, nil, err
		}
		body["knowledgeSpaceId"] = g.Space
		// The public admission includes these nullable fields. Forwarding the
		// request to the engine below uses its compact representation instead.
		for _, key := range []string{"query", "mode"} {
			if _, ok := body[key]; !ok {
				body[key] = nil
			}
		}
	}
	return g, body, nil
}

// KnowledgeFS verifies the presented capability and scope. No ambient
// identity is substituted on a stream request, even on the Console route.
func (s *Service) OpenProductStream(ctx context.Context, input domain.ProductStream, raw domain.Object) (domain.SpaceEvents, error) {
	var empty domain.SpaceEvents
	if s.ProductStream == nil {
		return empty, domain.ErrProductOperation
	}
	if input.Task != "" {
		query, err := ProductQuery("ResearchTaskStreamQuery", raw)
		if err != nil {
			return empty, err
		}
		input.Space = query["knowledgeSpaceId"]
		delete(query, "knowledgeSpaceId")
		input.Query = query
	} else {
		body, err := productPayload("AdmittedQueryRequest", raw)
		if err != nil {
			return empty, productValidation("AdmittedQueryRequest", raw)
		}
		input.Space = productText(body, "knowledgeSpaceId")
		input.Payload = body
	}
	return s.ProductStream(ctx, input)
}

func StreamControl(raw domain.Object) (string, error) {
	body, err := productPayload("StreamCapabilityPayload", raw)
	if err != nil {
		return "", err
	}
	return productText(body, "control_space_id"), nil
}
