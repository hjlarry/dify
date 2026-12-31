package domain

import (
	"encoding/json"
	"strings"
)

// Lindorm stores the logical collection prefix separately from the
// physical shared index. The four fields are part of 1.21.1 index_struct.
type LindormLayout struct {
	Shared    bool   `json:"using_ugc"`
	Dimension int    `json:"dimension"`
	Method    string `json:"index_type"`
	Distance  string `json:"distance_type"`
}

func (l LindormLayout) Valid() bool {
	return (l.Method == "hnsw" || l.Method == "flat") && (l.Distance == "l2" || l.Distance == "cosinesimil" || l.Distance == "innerproduct") && l.Dimension >= 0
}

func (k *Index) RestoreLindorm(raw Object) error {
	if k.Backend != "lindorm" {
		return nil
	}
	// Prior dedicated tables can lack layout metadata. Missing using_ugc
	// means dedicated even if new tables default to shared.
	l := k.Lindorm
	l.Shared = false
	if raw["using_ugc"] == true {
		l = LindormLayout{}
	}
	b, e := json.Marshal(raw)
	if e != nil || json.Unmarshal(b, &l) != nil {
		return ErrVectorRoute
	}
	l.Method = strings.ToLower(l.Method)
	l.Distance = strings.ToLower(l.Distance)
	if !l.Valid() || l.Shared && l.Dimension == 0 {
		return ErrVectorRoute
	}
	k.Lindorm = l
	return nil
}

func (k Index) VectorDetails(details Object) Object {
	details["backend"] = k.Backend
	details["collection"] = k.Collection
	if k.Backend == "lindorm" {
		if !k.Pinned {
			details["backend"] = ""
			details["collection"] = ""
		} else {
			k.Lindorm.Save(details)
		}
	}
	return details
}

func (l LindormLayout) Save(route Object) {
	route["using_ugc"] = l.Shared
	route["dimension"] = l.Dimension
	route["index_type"] = l.Method
	route["distance_type"] = l.Distance
}

func (k *Index) BindDimension(points []Point) error {
	if k.Backend != "lindorm" || len(points) == 0 {
		return nil
	}
	dim := len(points[0].Vector)
	if dim == 0 || k.Lindorm.Dimension != 0 && k.Lindorm.Dimension != dim {
		return ErrEmbedding
	}
	k.Lindorm.Dimension = dim
	return nil
}

// The first actual embedding resolves the target dimension. A pinned
// route cannot change its layout while a worker is publishing.
func (k Index) CanPin(want Index) bool {
	if k.Backend == "lindorm" && !k.Pinned && k.Lindorm.Dimension == 0 {
		k.Lindorm.Dimension = want.Lindorm.Dimension
	}
	return k.SameStore(want)
}
func (k Index) SameCollection(old Index) bool {
	if k.Backend != old.Backend || k.Collection != old.Collection {
		return false
	}
	if k.Backend != "lindorm" || !k.Lindorm.Shared && !old.Lindorm.Shared {
		return true
	}
	return k.Lindorm == old.Lindorm
}
