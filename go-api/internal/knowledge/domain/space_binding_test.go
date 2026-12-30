package domain

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSpaceBindingContract(t *testing.T) {
	const sample = `{"tenant_id":"12345678-1234-1234-1234-123456789abc","nonce":"11111111111111111111111111111111","issued_at":1600000000,"allow_create":false}`
	// Signed by the reference Python client.
	const sig = "11eb60e7575ca4b038453cccd6583fef2e3850236e99f37cf2d9faa0bad1ea66"
	key := strings.Repeat("AB", 32)
	if NewSpaceBindingKey("qdrant", key) != nil || NewSpaceBindingKey("tidb_on_qdrant", key[:62]) != nil || NewSpaceBindingKey("tidb_on_qdrant", strings.Repeat("x", 64)) != nil {
		t.Fatal("unexpected binding key")
	}
	k := NewSpaceBindingKey("tidb_on_qdrant", key)
	now := time.Unix(1600000000, 0)
	for _, sec := range []time.Duration{-61, -60, 0, 60, 61} {
		b, err := k.Authenticate([]byte(sample), sig, now.Add(sec*time.Second))
		if sec < -60 || sec > 60 {
			if err != ErrSpaceSignature {
				t.Fatal(sec, err)
			}
		} else if err != nil || b.Create || b.AdmissionOnly || b.Tenant == "" || b.Nonce == "" {
			t.Fatal(sec, err)
		}
	}
	for _, body := range []string{sample + " ", sample + sample, strings.Repeat("a", 4097)} {
		if _, err := k.Authenticate([]byte(body), sig, now); err != ErrSpaceSignature {
			t.Fatal(err)
		}
	}
	if _, err := k.Authenticate([]byte(sample), strings.ToUpper(sig), now); err != ErrSpaceSignature {
		t.Fatal(err)
	}
	parse := func(body Object) (SpaceBindingRequest, error) {
		data, _ := json.Marshal(body)
		return k.Authenticate(data, hex.EncodeToString(k.mac("kfs-tidb-request-v1\n", data)), now)
	}
	var body Object
	if err := json.Unmarshal([]byte(sample), &body); err != nil {
		t.Fatal(err)
	}
	batch := Object{"batch_id": strings.Repeat("c", 64), "dimension": 16384, "point_count": 64}
	body["admission_only"] = true
	body["allow_create"] = true
	body["admission"] = batch
	req, err := parse(body)
	if err != nil || !req.AdmissionOnly || req.Count != 64 || req.Dimension != 16384 {
		t.Fatal(req, err)
	}
	for key, value := range (Object{"tenant_id": "ABC", "nonce": strings.Repeat("B", 32), "issued_at": true, "allow_create": false, "admission": nil, "admission_only": nil, "unrecognized": "x"}) {
		old, had := body[key]
		body[key] = value
		if _, err = parse(body); err != ErrSpaceBinding {
			t.Fatal(key, err)
		}
		if had {
			body[key] = old
		} else {
			delete(body, key)
		}
	}
	for key, values := range map[string][]any{"point_count": {nil, true, "3", 3.5, 0, 65}, "dimension": {-1, 16385}, "batch_id": {"123", strings.Repeat("A", 64)}, "extra": {nil}} {
		old := batch[key]
		for _, value := range values {
			batch[key] = value
			if _, err = parse(body); err != ErrSpaceBinding {
				t.Fatal(key, value, err)
			}
		}
		batch[key] = old
	}
	first, err := k.Seal(req, TiDBBinding{}, "", 0)
	second, err2 := k.Seal(req, TiDBBinding{}, "", 0)
	if first == "" || first == second || err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	req.AdmissionOnly = false
	if _, err = k.Seal(req, TiDBBinding{}, "", 0); err != ErrVectorRoute {
		t.Fatal(err)
	}
}

func TestSpaceBindingGateway(t *testing.T) {
	for raw, want := range map[string]string{"https://Q.Test/": "https://q.test:6333", "https://q:8041": "https://q:8041", "http://q": "", "https://a@b": "", "https://q/x": "", "https://q?secret": "", "https://q#private": "", "https://q:0": "", "https://q:70000": "", "https://q\\path": "", "https://q\n": ""} {
		got, err := tidbGateway(raw)
		if got != want || (err == nil) != (want != "") {
			t.Fatal(raw, got, err)
		}
	}
}
