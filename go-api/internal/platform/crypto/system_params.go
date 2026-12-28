package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
)

var errSystemParams = errors.New("invalid system parameters")

// DecryptSystemParams reads 1.21.1's existing system OAuth client records.
// This legacy format is only used with trusted storage, never request bodies.
func DecryptSystemParams(key, encoded string) (map[string]any, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || key == "" || len(data) < 2*aes.BlockSize || len(data)%aes.BlockSize != 0 {
		return nil, errSystemParams
	}
	digest := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(digest[:])
	if err != nil {
		return nil, errSystemParams
	}
	body := data[aes.BlockSize:]
	cipher.NewCBCDecrypter(block, data[:aes.BlockSize]).CryptBlocks(body, body)
	size := int(body[len(body)-1])
	if size == 0 || size > aes.BlockSize {
		return nil, errSystemParams
	}
	for _, b := range body[len(body)-size:] {
		if int(b) != size {
			return nil, errSystemParams
		}
	}
	var client map[string]any
	if json.Unmarshal(body[:len(body)-size], &client) != nil || client == nil {
		return nil, errSystemParams
	}
	return client, nil
}
