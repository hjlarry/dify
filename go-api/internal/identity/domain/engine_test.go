package domain

import (
	"strconv"
	"testing"
)

func TestEngineStableRollout(t *testing.T) {
	for i := range 300 {
		id := strconv.Itoa(i)
		selected := false
		for p := 0; p <= 100; p++ {
			engine, _ := (EngineRules{Rollout: p}).EngineFor(id)
			if engine == GoEngine {
				if p == 0 {
					t.Fatal("zero rollout selected a workspace")
				}
				selected = true
			} else if selected || p == 100 {
				t.Fatalf("unstable rollout for %s at %d", id, p)
			}
		}
	}
	for _, p := range []int{-1, 101} {
		if engine, _ := (EngineRules{Rollout: p}).EngineFor("workspace"); engine != ClassicEngine {
			t.Fatal(engine)
		}
	}
}
