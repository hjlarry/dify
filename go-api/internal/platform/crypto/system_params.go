package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"unicode/utf8"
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
	return ParseSystemParams(body[:len(body)-size])
}

// ParseSystemParams keeps integer identifiers intact across a read and write.
func ParseSystemParams(body []byte) (map[string]any, error) {
	var client map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if !utf8.Valid(body) || !json.Valid(body) || dec.Decode(&client) != nil || client == nil {
		return nil, errSystemParams
	}
	return client, nil
}

// EncryptSystemParams writes the trusted system OAuth column used by
// 1.21.1. It is independent of tenant and deployment credential envelopes.
func EncryptSystemParams(key string, params map[string]any) (string, error) {
	if key == "" || params == nil {
		return "", errSystemParams
	}
	data, err := json.Marshal(params)
	if err != nil {
		return "", errSystemParams
	}
	digest := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(digest[:])
	if err != nil {
		return "", errSystemParams
	}
	n := aes.BlockSize - len(data)%aes.BlockSize
	data = append(data, bytes.Repeat([]byte{byte(n)}, n)...)
	out := make([]byte, aes.BlockSize+len(data))
	iv := out[:aes.BlockSize]
	if _, err = rand.Read(iv); err != nil {
		return "", errSystemParams
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out[aes.BlockSize:], data)
	return base64.StdEncoding.EncodeToString(out), nil
}
