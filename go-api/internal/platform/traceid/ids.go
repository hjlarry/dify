// Package traceid maps Dify records to the identifiers used by dify_trace_sdk.
package traceid

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Trace preserves nonzero UUIDs and 32-digit hex values supplied by callers.
func Trace(logical string) [16]byte {
	var id [16]byte
	candidate := strings.ReplaceAll(logical, "-", "")
	if len(candidate) == 32 {
		if _, err := hex.Decode(id[:], []byte(candidate)); err == nil && id != [16]byte{} {
			return id
		}
	}
	digest := sha256.Sum256([]byte("dify-trace:" + logical))
	id = [16]byte(digest[:16])
	if id == [16]byte{} {
		id[15] = 1
	}
	return id
}

func Span(logical string) [8]byte {
	digest := sha256.Sum256([]byte("dify-application-span:" + logical))
	id := [8]byte(digest[:8])
	if id == [8]byte{} {
		id[7] = 1
	}
	return id
}
