// Package wordpack stores compressed lists without plaintext in source control.
package wordpack

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"

	"github.com/klauspost/compress/zstd"
)

// The key ships with the application. This prevents casual plaintext searches,
// but cannot keep the dictionary secret from someone who has the executable.
var key = [32]byte{4, 251, 129, 21, 4, 191, 217, 110, 186, 48, 79, 213, 195, 237, 221, 173, 102, 199, 210, 206, 201, 100, 235, 133, 21, 205, 25, 103, 140, 247, 63, 170}

const maxSize = 8 << 20

func newCipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func Encode(data []byte, purpose string) ([]byte, error) {
	if len(data) == 0 || len(data) > maxSize {
		return nil, errors.New("invalid word list size")
	}
	aead, err := newCipher()
	if err != nil {
		return nil, err
	}
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer encoder.Close()
	compressed := encoder.EncodeAll(data, nil)
	return aead.Seal(nil, nil, compressed, []byte(purpose)), nil
}

func Decode(data []byte, purpose string) ([]byte, error) {
	aead, err := newCipher()
	if err != nil {
		return nil, err
	}
	compressed, err := aead.Open(nil, nil, data, []byte(purpose))
	if err != nil {
		return nil, err
	}
	decoder, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxSize))
	if err != nil {
		return nil, err
	}
	defer decoder.Close()
	return decoder.DecodeAll(compressed, nil)
}
