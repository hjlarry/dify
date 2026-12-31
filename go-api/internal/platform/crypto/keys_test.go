package crypto

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestExclusiveKeyCreation(t *testing.T) {
	k := CredentialKeys{Root: t.TempDir()}
	id := uuid.NewString()
	type result struct {
		public string
		err    error
	}
	ch := make(chan result, 5)
	for range cap(ch) {
		go func() {
			p, err := k.Create(t.Context(), id, true)
			ch <- result{p, err}
		}()
	}
	published := 0
	for range cap(ch) {
		r := <-ch
		if r.err == nil {
			published++
			if _, err := k.Load(t.Context(), id, true, r.public); err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(r.err, fs.ErrExist) {
			t.Fatal(r.err)
		}
	}
	dir := filepath.Join(k.Root, "privkeys", "deployments", id)
	entries, err := os.ReadDir(dir)
	if err != nil || published != 1 || len(entries) != 1 || entries[0].Name() != "private.pem" {
		t.Fatal("key publication", published, len(entries), err)
	}
	st, err := entries[0].Info()
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("key file permissions", err)
	}
}
