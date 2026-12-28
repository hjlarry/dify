package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"unicode/utf8"
)

// EncodeDSLReference reproduces services/dsl_dataset_reference.py for existing
// exports. This deterministic encoding is not an authorization check.
func EncodeDSLReference(workspace, id string) string {
	key := sha256.Sum256([]byte(workspace))
	block, _ := aes.NewCipher(key[:])
	n := aes.BlockSize - len(id)%aes.BlockSize
	buf := append([]byte(id), bytes.Repeat([]byte{byte(n)}, n)...)
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(buf, buf)
	return base64.StdEncoding.EncodeToString(buf)
}

// DecodeDSLReference returns an empty reference for malformed input. Callers
// still validate the identifier and its ownership in the current workspace.
func DecodeDSLReference(workspace, ref string) string {
	buf, err := base64.StdEncoding.DecodeString(ref)
	if err != nil || len(buf) == 0 || len(buf)%aes.BlockSize != 0 {
		return ""
	}
	key := sha256.Sum256([]byte(workspace))
	block, _ := aes.NewCipher(key[:])
	cipher.NewCBCDecrypter(block, key[:aes.BlockSize]).CryptBlocks(buf, buf)
	n := int(buf[len(buf)-1])
	if n < 1 || n > aes.BlockSize || !bytes.Equal(buf[len(buf)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
		return ""
	}
	if !utf8.Valid(buf[:len(buf)-n]) {
		return ""
	}
	return string(buf[:len(buf)-n])
}
