package crypto

import "testing"

func TestDifyDSLReference(t *testing.T) {
	const workspace = "923a1670-6ff6-4a03-821e-55017ef7d738"
	const id = "84ab38d4-015f-42be-9aa5-271ad6b64321"
	// Dify 1.21.1 export_dataset_reference() for this workspace and dataset.
	const ref = "I3AXyE51vNDRToz9jxIb3mDPG4TeYEamygtkBPZHp9R4h08uSh+BneLSLrFkFStE"
	if EncodeDSLReference(workspace, id) != ref || DecodeDSLReference(workspace, ref) != id {
		t.Fatal("incompatible reference")
	}
	if DecodeDSLReference("different", ref) != "" {
		t.Fatal("reference belongs to another workspace")
	}
	for _, bad := range []string{"", "eA==", ref[:50], "bad syntax"} {
		if DecodeDSLReference(workspace, bad) != "" {
			t.Fatal("unexpected reference")
		}
	}
}
