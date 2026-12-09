package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// ChunkedMagic identifies the streaming convergent AES-256-GCM binary format (VRMCHNK1).
	ChunkedMagic = "VRMCHNK1"
	// ChunkedHeaderSize is 8-byte magic + 4-byte uint32 BE chunkSize + 8-byte uint64 BE plainSize.
	ChunkedHeaderSize = 20
	// DefaultChunkSize is 1 MiB plaintext per AES-256-GCM chunk (low memory footprint for 100MB+ USDZ files).
	DefaultChunkSize uint32 = 1 * 1024 * 1024
	MinChunkSize     uint32 = 4 * 1024
	MaxChunkSize     uint32 = 16 * 1024 * 1024
	GCMTagSize              = 16

	// ConvergentChunkedIVPrefix marks roomKey-wrapped plaintext SHA-256 for chunked world assets ("v2c:<SealBox>").
	ConvergentChunkedIVPrefix = "v2c:"
	// ConvergentPskIVPrefix marks roomPassword-wrapped plaintext SHA-256 for HTTP clients ("v2p:<SealBox>").
	ConvergentPskIVPrefix = "v2p:"
)

var (
	ErrInvalidChunkedHeader = errors.New("invalid VRMCHNK1 chunked stream header")
	ErrInvalidChunkSize     = errors.New("invalid chunk size")
	ErrPlainHashMismatch    = errors.New("plaintext sha256 mismatch")
	ErrTruncatedStream      = errors.New("truncated chunked ciphertext stream")
	ErrTrailingData         = errors.New("unexpected trailing bytes after chunked ciphertext stream")
)

// DerivePasswordKey derives the 32-byte AES-256 key from roomPassword matching ComputeRoomAuth's salt domain.
func DerivePasswordKey(roomPassword string) [32]byte {
	return sha256.Sum256([]byte("vrmlan-pw:" + roomPassword))
}

// SealConvergentChunkedPlainHash wraps a 32-byte plaintext SHA-256 digest with roomKey ("v2c:<SealBox>").
func SealConvergentChunkedPlainHash(roomKey []byte, plainSum [32]byte) (string, error) {
	box, err := SealBox(roomKey, plainSum[:])
	if err != nil {
		return "", err
	}
	return ConvergentChunkedIVPrefix + box, nil
}

// UnsealConvergentChunkedPlainHash unwraps a "v2c:<SealBox>" metadata string using roomKey.
// Returns ok=false (with nil error) if ivMeta does not have the v2c: prefix.
func UnsealConvergentChunkedPlainHash(roomKey []byte, ivMeta string) (plainSum [32]byte, plainHashHex string, ok bool, err error) {
	if !strings.HasPrefix(ivMeta, ConvergentChunkedIVPrefix) {
		return plainSum, "", false, nil
	}
	raw, err := OpenBox(roomKey, strings.TrimPrefix(ivMeta, ConvergentChunkedIVPrefix))
	if err != nil {
		return plainSum, "", true, err
	}
	if len(raw) != 32 {
		return plainSum, "", true, errors.New("invalid unsealed world plain hash length")
	}
	copy(plainSum[:], raw)
	return plainSum, hex.EncodeToString(plainSum[:]), true, nil
}

// SealConvergentPskPlainHash wraps a 32-byte plaintext SHA-256 digest with DerivePasswordKey(roomPassword) ("v2p:<SealBox>").
func SealConvergentPskPlainHash(roomPassword string, plainSum [32]byte) (string, error) {
	if roomPassword == "" {
		return "", errors.New("roomPassword is empty")
	}
	pwKey := DerivePasswordKey(roomPassword)
	box, err := SealBox(pwKey[:], plainSum[:])
	if err != nil {
		return "", err
	}
	return ConvergentPskIVPrefix + box, nil
}

// UnsealConvergentPskPlainHash unwraps a "v2p:<SealBox>" metadata string using roomPassword.
func UnsealConvergentPskPlainHash(roomPassword string, ivMeta string) (plainSum [32]byte, plainHashHex string, ok bool, err error) {
	if !strings.HasPrefix(ivMeta, ConvergentPskIVPrefix) {
		return plainSum, "", false, nil
	}
	pwKey := DerivePasswordKey(roomPassword)
	raw, err := OpenBox(pwKey[:], strings.TrimPrefix(ivMeta, ConvergentPskIVPrefix))
	if err != nil {
		return plainSum, "", true, err
	}
	if len(raw) != 32 {
		return plainSum, "", true, errors.New("invalid unsealed psk plain hash length")
	}
	copy(plainSum[:], raw)
	return plainSum, hex.EncodeToString(plainSum[:]), true, nil
}

// ChunkedCipherSize returns the exact deterministic ciphertext byte length for plainSize & chunkSize.
func ChunkedCipherSize(plainSize int64, chunkSize uint32) int64 {
	if plainSize <= 0 {
		return ChunkedHeaderSize
	}
	cs := int64(chunkSize)
	if cs <= 0 {
		cs = int64(DefaultChunkSize)
	}
	chunks := (plainSize + cs - 1) / cs
	return ChunkedHeaderSize + plainSize + chunks*GCMTagSize
}

func deriveChunkNonce(baseNonce []byte, chunkIndex uint32) [NonceSize]byte {
	var nonce [NonceSize]byte
	copy(nonce[:], baseNonce[:NonceSize])
	tail := binary.BigEndian.Uint32(nonce[8:12]) ^ chunkIndex
	binary.BigEndian.PutUint32(nonce[8:12], tail)
	return nonce
}

// ComputeFileSHA256 streams path from disk (64 KiB buffer) and returns its SHA-256 digest and byte size.
func ComputeFileSHA256(path string) (sum [32]byte, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return sum, 0, err
	}
	defer f.Close()

	h := sha256.New()
	buf := make([]byte, 64*1024)
	n, err := io.CopyBuffer(h, f, buf)
	if err != nil {
		return sum, 0, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, n, nil
}

// EncryptStreamConvergent streams plaintext from src into dst using the VRMCHNK1 convergent chunked
// AES-256-GCM format, reusing DeriveConvergentAvatarKeyAndNonce(plainSum) with ~chunkSize memory.
// It returns the 64-char lowercase hex SHA-256 of the entire emitted ciphertext stream and total bytes written.
func EncryptStreamConvergent(src io.Reader, plainSize int64, plainSum [32]byte, dst io.Writer, chunkSize uint32) (blobHashHex string, written int64, err error) {
	if plainSize < 0 {
		return "", 0, errors.New("negative plainSize")
	}
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	if chunkSize < MinChunkSize || chunkSize > MaxChunkSize {
		return "", 0, fmt.Errorf("%w: %d", ErrInvalidChunkSize, chunkSize)
	}

	blobKey, baseNonce := DeriveConvergentAvatarKeyAndNonce(plainSum)
	block, err := aes.NewCipher(blobKey)
	if err != nil {
		return "", 0, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", 0, err
	}

	blobHasher := sha256.New()
	out := io.MultiWriter(dst, blobHasher)

	var hdr [ChunkedHeaderSize]byte
	copy(hdr[0:8], ChunkedMagic)
	binary.BigEndian.PutUint32(hdr[8:12], chunkSize)
	binary.BigEndian.PutUint64(hdr[12:20], uint64(plainSize))
	if _, err := out.Write(hdr[:]); err != nil {
		return "", 0, err
	}
	written += ChunkedHeaderSize

	plainHasher := sha256.New()
	plainBuf := make([]byte, chunkSize)
	cipherBuf := make([]byte, int(chunkSize)+GCMTagSize)

	var remaining = plainSize
	var chunkIndex uint32
	for remaining > 0 {
		want := int64(chunkSize)
		if remaining < want {
			want = remaining
		}
		if _, err := io.ReadFull(src, plainBuf[:want]); err != nil {
			return "", 0, fmt.Errorf("read plaintext chunk %d: %w", chunkIndex, err)
		}
		plainHasher.Write(plainBuf[:want])

		nonce := deriveChunkNonce(baseNonce, chunkIndex)
		sealed := gcm.Seal(cipherBuf[:0], nonce[:], plainBuf[:want], nil)
		if _, err := out.Write(sealed); err != nil {
			return "", 0, fmt.Errorf("write ciphertext chunk %d: %w", chunkIndex, err)
		}
		written += int64(len(sealed))
		remaining -= want
		chunkIndex++
	}

	// Ensure src had no extra unread bytes beyond plainSize.
	var extra [1]byte
	if n, rErr := src.Read(extra[:]); n > 0 || (rErr != nil && !errors.Is(rErr, io.EOF)) {
		if n > 0 {
			return "", 0, errors.New("plaintext stream longer than declared plainSize")
		}
		return "", 0, rErr
	}

	var actualPlainSum [32]byte
	copy(actualPlainSum[:], plainHasher.Sum(nil))
	if actualPlainSum != plainSum {
		return "", 0, ErrPlainHashMismatch
	}

	return hex.EncodeToString(blobHasher.Sum(nil)), written, nil
}

// DecryptStreamConvergent streams a VRMCHNK1 ciphertext stream from src, decrypting and authenticating
// each chunk into dst with ~chunkSize memory, and verifies the final decrypted SHA-256 matches plainSum.
func DecryptStreamConvergent(src io.Reader, plainSum [32]byte, dst io.Writer) (int64, error) {
	var hdr [ChunkedHeaderSize]byte
	if _, err := io.ReadFull(src, hdr[:]); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidChunkedHeader, err)
	}
	if !bytes.Equal(hdr[0:8], []byte(ChunkedMagic)) {
		return 0, ErrInvalidChunkedHeader
	}
	chunkSize := binary.BigEndian.Uint32(hdr[8:12])
	if chunkSize < MinChunkSize || chunkSize > MaxChunkSize {
		return 0, fmt.Errorf("%w: %d", ErrInvalidChunkSize, chunkSize)
	}
	plainSizeU64 := binary.BigEndian.Uint64(hdr[12:20])
	if plainSizeU64 > uint64(1<<62) {
		return 0, ErrInvalidChunkedHeader
	}
	plainSize := int64(plainSizeU64)

	blobKey, baseNonce := DeriveConvergentAvatarKeyAndNonce(plainSum)
	block, err := aes.NewCipher(blobKey)
	if err != nil {
		return 0, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return 0, err
	}

	plainHasher := sha256.New()
	out := io.MultiWriter(dst, plainHasher)

	cipherBuf := make([]byte, int(chunkSize)+GCMTagSize)
	plainBuf := make([]byte, chunkSize)

	remaining := plainSize
	var chunkIndex uint32
	for remaining > 0 {
		pLen := int64(chunkSize)
		if remaining < pLen {
			pLen = remaining
		}
		cLen := pLen + GCMTagSize
		if _, err := io.ReadFull(src, cipherBuf[:cLen]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return 0, fmt.Errorf("%w at chunk %d", ErrTruncatedStream, chunkIndex)
			}
			return 0, err
		}
		nonce := deriveChunkNonce(baseNonce, chunkIndex)
		opened, err := gcm.Open(plainBuf[:0], nonce[:], cipherBuf[:cLen], nil)
		if err != nil {
			return 0, fmt.Errorf("decrypt chunk %d: %w", chunkIndex, err)
		}
		if _, err := out.Write(opened); err != nil {
			return 0, err
		}
		remaining -= pLen
		chunkIndex++
	}

	// Ensure no trailing garbage bytes remain in ciphertext stream.
	var extra [1]byte
	if n, rErr := src.Read(extra[:]); n > 0 {
		return 0, ErrTrailingData
	} else if rErr != nil && !errors.Is(rErr, io.EOF) {
		return 0, rErr
	}

	var actualPlainSum [32]byte
	copy(actualPlainSum[:], plainHasher.Sum(nil))
	if actualPlainSum != plainSum {
		return 0, ErrPlainHashMismatch
	}
	return plainSize, nil
}

// EncryptFileConvergentChunked streams srcPath to an atomic temp file and renames it to dstPath
// using the VRMCHNK1 convergent chunked AES-256-GCM format.
func EncryptFileConvergentChunked(srcPath, dstPath string, chunkSize uint32) (plainHashHex, blobHashHex string, plainSize, cipherSize int64, err error) {
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	plainSum, plainSize, err := ComputeFileSHA256(srcPath)
	if err != nil {
		return "", "", 0, 0, err
	}
	plainHashHex = hex.EncodeToString(plainSum[:])

	src, err := os.Open(srcPath)
	if err != nil {
		return "", "", 0, 0, err
	}
	defer src.Close()

	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", "", 0, 0, err
	}
	tmp, err := os.CreateTemp(dstDir, ".enc-*.tmp")
	if err != nil {
		return "", "", 0, 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	blobHashHex, cipherSize, err = EncryptStreamConvergent(src, plainSize, plainSum, tmp, chunkSize)
	if err != nil {
		return "", "", 0, 0, err
	}
	if err := tmp.Close(); err != nil {
		return "", "", 0, 0, err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		// On Windows, Rename fails if dstPath already exists; remove & retry or treat as dedup hit.
		if _, statErr := os.Stat(dstPath); statErr == nil {
			_ = os.Remove(dstPath)
			if err2 := os.Rename(tmpPath, dstPath); err2 != nil {
				return "", "", 0, 0, err2
			}
		} else {
			return "", "", 0, 0, err
		}
	}
	cleanup = false
	return plainHashHex, blobHashHex, plainSize, cipherSize, nil
}

// DecryptFileConvergentChunked streams a VRMCHNK1 encrypted file srcPath into an atomic temp file
// and renames it to dstPath, verifying chunk GCM tags and overall plaintext SHA-256 == plainSum.
func DecryptFileConvergentChunked(srcPath, dstPath string, plainSum [32]byte) (int64, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dstDir, ".dec-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	plainSize, err := DecryptStreamConvergent(src, plainSum, tmp)
	if err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		if _, statErr := os.Stat(dstPath); statErr == nil {
			_ = os.Remove(dstPath)
			if err2 := os.Rename(tmpPath, dstPath); err2 != nil {
				return 0, err2
			}
		} else {
			return 0, err
		}
	}
	cleanup = false
	return plainSize, nil
}
