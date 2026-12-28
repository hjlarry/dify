package domain

import (
	"errors"
	"math"
)

var ErrEmbedding = errors.New("embedding model returned unusable vectors")

// Keys include the workspace because tenants can point the same named model at
// different providers. Previously cached unscoped entries stay untouched.
type EmbeddingCache struct {
	Tenant, Provider, Model string
	Query                   bool
}

func (c EmbeddingCache) Hash(key string) string {
	return TextHash(c.Tenant + "\x00" + c.Provider + "\x00" + c.Model + "\x00" + key)
}

func NormalizeVector(v []float64) error {
	var norm float64
	for _, x := range v {
		norm += x * x
	}
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return ErrEmbedding
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] /= norm
	}
	return nil
}
