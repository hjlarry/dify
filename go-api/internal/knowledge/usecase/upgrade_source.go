package usecase

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) createUpgradeSource(ctx context.Context, j domain.UpgradeStep) domain.UpgradeOutcome {
	if j.Item == "" {
		return domain.UpgradeOutcome{Next: "submitting_documents"}
	}
	if j.SpaceState == "provisioning" {
		return domain.UpgradeOutcome{Pending: true}
	}
	if j.SpaceState != "active" || j.Control == "" {
		return domain.UpgradeFailure("Upgrade Space is not active")
	}
	if j.Source["kind"] == "online_document" && domain.Text(j.Source["credential_id"]) == "" {
		return domain.UpgradeFailure("A matching Notion datasource credential is unavailable")
	}
	operation := "upgrade:" + j.Job + ":" + j.Item
	plan, err := prepareInitial(domain.InitialSource{Command: operation, Payload: j.Source})
	if err != nil {
		return domain.UpgradeFailure("Invalid upgrade Source configuration")
	}
	t := ConsoleProduct(j.Tenant, j.Owner, j.Control)
	i := initialImport{sourceSession{s, t}, plan}
	row, err := i.ensureSource(ctx)
	if errors.Is(err, errInitialPending) {
		return domain.UpgradeOutcome{Pending: true}
	}
	if err != nil {
		return domain.UpgradeFailure("KnowledgeFS Source creation failed")
	}
	source, connection := productText(row, "id"), productText(row, "connection_id")
	if uuid.Validate(source) != nil || uuid.Validate(connection) != nil {
		return domain.UpgradeFailure("Initial Source has no connection")
	}
	if err = i.activateSource(ctx, row, domain.Object{"preview": false, "upgradeJobId": operation}); err != nil {
		return domain.UpgradeFailure("KnowledgeFS Source activation failed")
	}
	// Once the Source is active it is usable independently of its first
	// sync. Keep it active on submission failure so the owner can retry.
	out := domain.UpgradeOutcome{Source: source, Connection: connection}
	op, call, err := plan.workflow()
	if err == nil {
		var run domain.Object
		run, err = s.spaceJSON(ctx, t, op, source, call, "SourceWorkflowResponse")
		if err == nil && uuid.Validate(productText(run, "id")) == nil && (run["source_id"] == nil || run["source_id"] == source) {
			out.Workflow = productText(run, "id")
			return out
		}
	}
	out.Warning = "KnowledgeFSProductError"
	return out
}
