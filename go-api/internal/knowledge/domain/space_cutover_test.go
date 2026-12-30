package domain

import (
	"testing"
	"time"
)

// Canonical IDs from Dify 1.21.1 services.knowledge_fs.cutover.
func TestSpaceCutoverIdentity(t *testing.T) {
	const tenant = "11111111-1111-1111-1111-111111111111"
	for _, tc := range []struct {
		op         string
		rev        int64
		digest, id string
	}{
		{FreezeWorkspace, 6, "5c0d1e5a2f5d2718d3338c9e31610b50e9c37127e1ee2d548b5c9a6f7ec29e2e", "2724d2cb035cb6cf201d354d452da9ee31955cce4a249ea825753e27e085cb8c"},
		{ActivateWorkspace, 8, "c79d4aa665e122c4688a5ae154c54d3c7fc25df8cc0f16ebe317d3d3415d02eb", "59e08da740c0e6bd12d3314d2dcc85597a8719a598c99ecd9482193781449317"},
	} {
		got, err := EmptyCutover(tenant, tc.op, tc.rev)
		if err != nil || got.Control != "661cd42c-6ede-535a-ac86-b0140df51667" || got.Trace != "sha256:"+tc.id || got.Digest != "sha256:"+tc.digest || got.Action() == "" {
			t.Fatal(got, err)
		}
	}
	for _, revision := range []int64{0, -1, 9007199254740992} {
		if _, err := EmptyCutover(tenant, FreezeWorkspace, revision); err == nil {
			t.Fatal("accepted revision", revision)
		}
	}
}

func TestSpaceCutoverShadowEvidence(t *testing.T) {
	at := time.Date(2026, 7, 21, 18, 0, 0, 0, time.UTC)
	if got := EmptyShadowDigest("11111111-1111-1111-1111-111111111112", at); got != "sha256:4b9010b48a8598d8b33688b1783e5003a90f8718d772bb918725a839bb799882" {
		t.Fatal(got)
	}
}
