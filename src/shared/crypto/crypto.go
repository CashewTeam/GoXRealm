package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"

	"vrmlanserver/src/shared/protocol"
)

const (
	KeySize   = 32 // AES-256
	NonceSize = 12 // GCM standard 96-bit nonce
)

var (
	ErrInvalidKey       = errors.New("key must be 32 bytes")
	ErrInvalidNonce     = errors.New("nonce must be 12 bytes")
	ErrCiphertextShort  = errors.New("ciphertext too short")
	ErrInvalidPublicKey = errors.New("invalid X25519 public key")
)

// GenerateKeyPair generates an ephemeral X25519 key pair and returns (priv, pubBase64).
func GenerateKeyPair() (*ecdh.PrivateKey, string, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	return priv, base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()), nil
}

// GenerateRandomKey returns 32 cryptographically secure random bytes (for a Room key).
func GenerateRandomKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	return key, nil
}

// GenerateNonce returns a random 12-byte GCM nonce.
func GenerateNonce() ([]byte, error) {
	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return nonce, nil
}

// DeriveSessionKey performs X25519 ECDH with peerPubB64 and binds roomPassword (may be empty)
// via HMAC-SHA256 to produce a 32-byte AES-256 session key.
func DeriveSessionKey(priv *ecdh.PrivateKey, peerPubB64 string, roomPassword string) ([]byte, error) {
	pubBytes, err := base64.StdEncoding.DecodeString(peerPubB64)
	if err != nil {
		return nil, ErrInvalidPublicKey
	}
	peerPub, err := ecdh.X25519().NewPublicKey(pubBytes)
	if err != nil {
		return nil, ErrInvalidPublicKey
	}
	shared, err := priv.ECDH(peerPub)
	if err != nil {
		return nil, err
	}
	salt := sha256.Sum256([]byte("vrmlan-psk:" + roomPassword))
	mac := hmac.New(sha256.New, salt[:])
	mac.Write([]byte("vrmlan-session-v1:"))
	mac.Write(shared)
	return mac.Sum(nil), nil
}

// ComputeRoomAuth generates a non-plaintext password proof bound to the client's ephemeral pubkey.
func ComputeRoomAuth(roomPassword, clientPubB64 string) string {
	if roomPassword == "" {
		return ""
	}
	pwHash := sha256.Sum256([]byte("vrmlan-pw:" + roomPassword))
	mac := hmac.New(sha256.New, pwHash[:])
	mac.Write([]byte("vrmlan-auth-v1:"))
	mac.Write([]byte(clientPubB64))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyRoomAuth verifies roomAuth against the configured roomPassword using constant-time compare.
func VerifyRoomAuth(roomPassword, clientPubB64, providedAuth string) bool {
	if roomPassword == "" {
		return true
	}
	expected := ComputeRoomAuth(roomPassword, clientPubB64)
	return hmac.Equal([]byte(expected), []byte(providedAuth))
}

// EncryptWithNonce encrypts plaintext with AES-256-GCM using the given 32-byte key and 12-byte nonce.
func EncryptWithNonce(key, nonce, plaintext []byte) ([]byte, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	if len(nonce) != NonceSize {
		return nil, ErrInvalidNonce
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, nonce, plaintext, nil), nil
}

// DecryptWithNonce decrypts AES-256-GCM ciphertext using the given 32-byte key and 12-byte nonce.
func DecryptWithNonce(key, nonce, ciphertext []byte) ([]byte, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	if len(nonce) != NonceSize {
		return nil, ErrInvalidNonce
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, ciphertext, nil)
}

// SealBox generates a random 12-byte nonce and returns (nonce || ciphertext) base64-encoded.
// Used for wrapping the 32-byte room key during handshake / room switch.
func SealBox(key, plaintext []byte) (string, error) {
	nonce, err := GenerateNonce()
	if err != nil {
		return "", err
	}
	ct, err := EncryptWithNonce(key, nonce, plaintext)
	if err != nil {
		return "", err
	}
	combined := make([]byte, NonceSize+len(ct))
	copy(combined[:NonceSize], nonce)
	copy(combined[NonceSize:], ct)
	return base64.StdEncoding.EncodeToString(combined), nil
}

// OpenBox decodes and decrypts a base64 SealBox payload.
func OpenBox(key []byte, boxB64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(boxB64)
	if err != nil {
		return nil, err
	}
	if len(raw) < NonceSize+16 {
		return nil, ErrCiphertextShort
	}
	return DecryptWithNonce(key, raw[:NonceSize], raw[NonceSize:])
}

// BinaryFrameNonce derives the deterministic 12-byte GCM nonce for encrypted binary frames:
// [MsgType(1B) | 0x00(3B) | PlayerID(4B) | SeqNum(4B)].
func BinaryFrameNonce(hdr protocol.BinaryHeader) [NonceSize]byte {
	var nonce [NonceSize]byte
	nonce[0] = hdr.MsgType
	binary.BigEndian.PutUint32(nonce[4:8], hdr.PlayerID)
	binary.BigEndian.PutUint32(nonce[8:12], hdr.SeqNum)
	return nonce
}
