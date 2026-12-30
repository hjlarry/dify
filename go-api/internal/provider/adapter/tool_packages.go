package adapter

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// ToolPackages uses the batch declaration endpoint, without downloading,
// installing or authorizing any plugins. A package that changed since the
// search cannot become a dependency of the current proposal.
func (p Packages) ToolPackages(ctx context.Context, hits []domain.MarketplacePlugin) ([]domain.ToolPackage, error) {
	ids := []string{}
	wanted := map[string]string{}
	for _, hit := range hits {
		if hit.Category != "tool" || !domain.ValidPluginID(hit.PluginID) || !domain.ValidIdentifier(hit.Identifier) || !strings.HasPrefix(hit.Identifier, hit.PluginID+":"+hit.Version+"@") {
			continue
		}
		if _, ok := wanted[hit.PluginID]; !ok {
			ids = append(ids, hit.PluginID)
		}
		wanted[hit.PluginID] = hit.Identifier
	}
	result := []domain.ToolPackage{}
	if len(ids) == 0 {
		return result, nil
	}
	type identity struct {
		Name string `json:"name"`
	}
	var response struct {
		Data struct {
			Plugins []struct {
				marketplaceRelease
				Tool *struct {
					Identity identity `json:"identity"`
					Tools    []struct {
						Identity   identity                      `json:"identity"`
						Parameters []domain.MarketplaceParameter `json:"parameters"`
						Output     domain.Object                 `json:"output_schema"`
					} `json:"tools"`
				} `json:"tool"`
			} `json:"plugins"`
		} `json:"data"`
	}
	if err := p.marketplace(ctx, "batch", domain.Object{"plugin_ids": ids}, &response); err != nil {
		return nil, err
	}
	if response.Data.Plugins == nil {
		return nil, domain.ErrProtocol
	}
	for _, item := range response.Data.Plugins {
		id, ok := wanted[item.PluginID]
		if !ok || id != item.Identifier || item.Tool == nil {
			continue
		}
		delete(wanted, item.PluginID)
		if item.Tool.Identity.Name == "" {
			return nil, domain.ErrProtocol
		}
		pkg := domain.ToolPackage{Plugin: item.PluginID, Identifier: id, Provider: item.PluginID + "/" + item.Tool.Identity.Name, Tools: []domain.MarketplaceAction{}}
		for _, t := range item.Tool.Tools {
			if t.Identity.Name == "" {
				return nil, domain.ErrProtocol
			}
			action := domain.MarketplaceAction{Name: t.Identity.Name, Parameters: []domain.MarketplaceParameter{}, Output: t.Output}
			for _, parameter := range t.Parameters {
				switch parameter.Default.(type) {
				case nil, string, bool, float64:
				default:
					continue
				}
				if parameter.Name == "" || parameter.Type == "" || parameter.Form == "" {
					return nil, domain.ErrProtocol
				}
				if parameter.Type == "secret-input" {
					parameter.Default = nil
				}
				action.Parameters = append(action.Parameters, parameter)
			}
			pkg.Tools = append(pkg.Tools, action)
		}
		result = append(result, pkg)
	}
	return result, nil
}
