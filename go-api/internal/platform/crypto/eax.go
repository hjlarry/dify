package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"errors"
)

const (
	eaxBlockSize = 16
	eaxTagSize   = 16
)

// ErrAuthFailed is returned when AES-EAX tag verification fails.
var ErrAuthFailed = errors.New("aes-eax: authentication failed")

// EncryptEAX encrypts plaintext with AES-EAX (16-byte nonce, 16-byte tag),
// matching PyCryptodome's AES.new(key, AES.MODE_EAX, nonce=nonce).
func EncryptEAX(key, nonce, plaintext, aad []byte) (ciphertext, tag []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}

	nMac := omac(block, 0, nonce)
	hMac := omac(block, 1, aad)

	ciphertext = make([]byte, len(plaintext))
	stream := cipher.NewCTR(block, nMac)
	stream.XORKeyStream(ciphertext, plaintext)

	cMac := omac(block, 2, ciphertext)
	tag = make([]byte, eaxTagSize)
	for i := 0; i < eaxTagSize; i++ {
		tag[i] = nMac[i] ^ hMac[i] ^ cMac[i]
	}
	return ciphertext, tag, nil
}

// DecryptEAX verifies the 16-byte EAX tag and decrypts ciphertext,
// matching PyCryptodome's cipher.decrypt_and_verify(ciphertext, tag).
func DecryptEAX(key, nonce, ciphertext, tag, aad []byte) ([]byte, error) {
	if len(tag) != eaxTagSize {
		return nil, ErrAuthFailed
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	nMac := omac(block, 0, nonce)
	hMac := omac(block, 1, aad)
	cMac := omac(block, 2, ciphertext)

	expected := make([]byte, eaxTagSize)
	for i := 0; i < eaxTagSize; i++ {
		expected[i] = nMac[i] ^ hMac[i] ^ cMac[i]
	}
	if subtle.ConstantTimeCompare(expected, tag) != 1 {
		return nil, ErrAuthFailed
	}

	plaintext := make([]byte, len(ciphertext))
	stream := cipher.NewCTR(block, nMac)
	stream.XORKeyStream(plaintext, ciphertext)
	return plaintext, nil
}

// omac computes OMAC1 (AES-CMAC) of ([0]*15 || tweak || msg).
func omac(block cipher.Block, tweak byte, msg []byte) []byte {
	k1, k2 := cmacSubkeys(block)

	// Build tagged message: 15 zero bytes + 1 tweak byte + msg.
	data := make([]byte, eaxBlockSize+len(msg))
	data[eaxBlockSize-1] = tweak
	copy(data[eaxBlockSize:], msg)

	n := len(data) / eaxBlockSize
	complete := len(data)%eaxBlockSize == 0
	if !complete {
		n++
	}

	var lastBlock [eaxBlockSize]byte
	if complete {
		copy(lastBlock[:], data[(n-1)*eaxBlockSize:])
		xorBytes(lastBlock[:], k1[:])
	} else {
		rem := data[(n-1)*eaxBlockSize:]
		copy(lastBlock[:], rem)
		lastBlock[len(rem)] = 0x80
		xorBytes(lastBlock[:], k2[:])
	}

	var x [eaxBlockSize]byte
	var y [eaxBlockSize]byte
	for i := 0; i < n-1; i++ {
		copy(y[:], data[i*eaxBlockSize:(i+1)*eaxBlockSize])
		xorBytes(y[:], x[:])
		block.Encrypt(x[:], y[:])
	}
	copy(y[:], lastBlock[:])
	xorBytes(y[:], x[:])
	block.Encrypt(x[:], y[:])
	return x[:]
}

func cmacSubkeys(block cipher.Block) (k1, k2 [eaxBlockSize]byte) {
	var zero [eaxBlockSize]byte
	var l [eaxBlockSize]byte
	block.Encrypt(l[:], zero[:])
	k1 = shiftLeftAndXorRb(l)
	k2 = shiftLeftAndXorRb(k1)
	return k1, k2
}

func shiftLeftAndXorRb(in [eaxBlockSize]byte) [eaxBlockSize]byte {
	var out [eaxBlockSize]byte
	var carry byte
	for i := eaxBlockSize - 1; i >= 0; i-- {
		out[i] = (in[i] << 1) | carry
		carry = in[i] >> 7
	}
	if in[0]&0x80 != 0 {
		out[eaxBlockSize-1] ^= 0x87
	}
	return out
}

func xorBytes(dst, src []byte) {
	for i := range dst {
		dst[i] ^= src[i]
	}
}
