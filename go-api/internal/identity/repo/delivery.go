package repo

import (
	"errors"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

func deliveryError(err error) error {
	if errors.Is(err, db.ErrDelivery) {
		return domain.ErrUnavailable
	}
	return err
}
