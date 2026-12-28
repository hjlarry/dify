package domain

import (
	"context"
	"errors"
)

// Cost is selected by the host from a verified installation and the tenant's
// active pool. Never accept a price, a grant or a bucket from model parameters.
type Cost struct {
	Bucket      string
	Amount      int64
	ProviderRow string
}

var ErrSettlement = errors.New("could not confirm model usage settlement")

type Meter interface {
	Language(context.Context, Model, func(func(Chunk) error) error, func(Chunk) error) error
	Unary(context.Context, Model, func() error) error
}
