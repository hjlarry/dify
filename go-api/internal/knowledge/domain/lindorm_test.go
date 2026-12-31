package domain

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestLindormLayout(t *testing.T) {
	old := Index{Tenant: "local", Dataset: "ds", Pinned: true, Collection: "Original", Backend: "lindorm", Lindorm: LindormLayout{Shared: true, Dimension: 32, Method: "flat", Distance: "innerproduct"}}
	data, err := json.Marshal(old.VectorDetails(Object{"nodes": []string{"first"}}))
	var details Object
	if err != nil || json.Unmarshal(data, &details) != nil {
		t.Fatal(err)
	}
	restored := Index{Backend: Text(details["backend"]), Collection: Text(details["collection"])}
	if err = restored.RestoreLindorm(details); err != nil || !restored.SameCollection(old) || restored.Lindorm != old.Lindorm {
		t.Fatal(restored, err)
	}
	if err = restored.RestoreLindorm(Object{}); err != nil || restored.Lindorm.Shared || restored.SameCollection(old) {
		t.Fatal(restored, err)
	}
	for _, key := range []string{"dimension", "index_type", "distance_type"} {
		missing := old.VectorDetails(Object{})
		delete(missing, key)
		if e := old.RestoreLindorm(missing); !errors.Is(e, ErrVectorRoute) {
			t.Fatal(key, e)
		}
	}
	newIndex := old
	newIndex.Pinned = false
	newIndex.Lindorm.Dimension = 0
	if !newIndex.CanPin(old) || old.CanPin(newIndex) || newIndex.SameStore(old) {
		t.Fatal("bad initial binding")
	}
	if e := newIndex.BindDimension([]Point{{Vector: []float64{1, 0}}}); e != nil || newIndex.Lindorm.Dimension != 2 || newIndex.CanPin(old) {
		t.Fatal(newIndex, e)
	}
	if e := newIndex.BindDimension([]Point{{Vector: []float64{1}}}); !errors.Is(e, ErrEmbedding) {
		t.Fatal(e)
	}
}
