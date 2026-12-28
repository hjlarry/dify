package adapter

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// OnlineDocuments relays page batches as the plugin emits them. The same
// workspace may span several messages.
func (c *Client) OnlineDocuments(ctx context.Context, d domain.Dispatch, emit func(domain.Object) error) error {
	data := domain.Object{"datasource": d.ID.Name, "datasource_parameters": domain.Object{}}
	return c.stream(ctx, d, "datasource/get_online_document_pages", data, func(raw json.RawMessage) error {
		var chunk struct {
			Result []domain.Object `json:"result"`
		}
		if json.Unmarshal(raw, &chunk) != nil || chunk.Result == nil {
			return domain.ErrProtocol
		}
		for _, workspace := range chunk.Result {
			if _, ok := workspace["pages"].([]any); !ok {
				return domain.ErrProtocol
			}
			if err := emit(workspace); err != nil {
				return err
			}
		}
		return nil
	})
}
