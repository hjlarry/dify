package usecase

import (
	"cmp"
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var errInitialPending = errors.New("KnowledgeFS initial import is not ready")

type initialImport struct {
	service *Service
	target  ProductTarget
	plan    initialPlan
}

func (i initialImport) find(ctx context.Context, operation, model string, match func(domain.Object) bool) (domain.Object, error) {
	query := map[string]string{"limit": "200"}
	seen := map[string]bool{}
	for {
		page, err := i.service.spaceJSON(ctx, i.target, operation, "", domain.ProductCall{Query: query}, model)
		if err != nil {
			return nil, err
		}
		for _, v := range productItems(page) {
			row := v.(domain.Object)
			if match(row) {
				return row, nil
			}
		}
		cursor := productText(page, "next_cursor")
		if cursor == "" {
			return nil, nil
		}
		if seen[cursor] {
			return nil, domain.ErrRetrieval
		}
		seen[cursor] = true
		query["cursor"] = cursor
	}
}

func (i initialImport) connection(ctx context.Context, credential domain.SourceCredential) (string, error) {
	p := i.plan
	list, err := i.service.spaceJSON(ctx, i.target, "listSourceProviders", "", domain.ProductCall{}, "SourceProviderListResponse")
	if err != nil {
		return "", err
	}
	available := false
	for _, v := range productItems(list) {
		provider := v.(domain.Object)
		if provider["id"] == p.providerID() && provider["available"] == true {
			available = true
			break
		}
	}
	if !available {
		return "", domain.ErrProductOperation
	}
	expected := p.configuration(credential.ID)
	row, err := i.find(ctx, "listSourceConnections", "SourceConnectionListResponse", func(row domain.Object) bool {
		if row["provider_id"] != p.providerID() {
			return false
		}
		config := row["configuration"].(domain.Object)
		for key, value := range expected {
			if config[key] != value {
				return false
			}
		}
		return true
	})
	if err != nil {
		return "", err
	}
	if row == nil {
		// Dify's connector runtime resolves this ID using its own credentials.
		// Never forward the sealed or decrypted secret to KnowledgeFS.
		body, err := productPayload("SourceConnectionCreatePayload", domain.Object{
			"authKind": "endpoint", "configuration": expected, "credentials": domain.Object{},
			"name": cmp.Or(credential.Name, p.provider.Name), "providerId": p.providerID(),
		})
		if err != nil {
			return "", err
		}
		row, err = i.service.spaceJSON(ctx, i.target, "createSourceConnection", "", domain.ProductCall{Payload: body}, "SourceConnectionResponse")
		if err != nil {
			return "", err
		}
		if row["status"] != "active" {
			return "", errInitialPending
		}
	}
	switch row["status"] {
	case "active":
		return productText(row, "id"), nil
	case "provisioning":
		return "", errInitialPending
	default:
		return "", domain.ErrSourceCredential
	}
}

func (i initialImport) sourceID(ctx context.Context) (string, error) {
	p := i.plan
	source, err := i.find(ctx, "listSources", "SourceListResponse", func(row domain.Object) bool {
		metadata, _ := row["metadata"].(domain.Object)
		return metadata["clientRequestId"] == p.request
	})
	if err != nil {
		return "", err
	}
	if source != nil {
		return productText(source, "id"), nil
	}
	credential, err := i.service.Store.SourceCredential(ctx, domain.Scope{Tenant: i.target.Tenant, Account: i.target.User}, p.provider, productText(p.data, "credential_id"), false)
	if err != nil {
		return "", err
	}
	connection, err := i.connection(ctx, credential)
	if err != nil {
		return "", err
	}
	body, err := p.source(credential.ID, connection)
	if err != nil {
		return "", err
	}
	source, err = i.service.spaceJSON(ctx, i.target, "createSource", "", domain.ProductCall{Payload: body}, "SourceResponse")
	if err != nil {
		return "", err
	}
	return productText(source, "id"), nil
}
