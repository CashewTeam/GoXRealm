package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	vrmcrypto "vrmlanserver/src/shared/crypto"
)

var (
	ErrInvalidHash        = errors.New("invalid sha256 avatar hash")
	ErrDownloadHashFailed = errors.New("downloaded avatar sha256 mismatch")
)

type blobIndexEntry struct {
	plainPath  string
	cipherSize int64
}

// AvatarCache manages local disk storage of plaintext VRM models indexed by SHA-256,
// shared across Desktop and Headless clients. When convergent indexing is enabled for
// an embedded server, it structurally implements server/core.LocalPlainAvatarProvider.
type AvatarCache struct {
	dir        string
	httpClient *http.Client

	mu                sync.RWMutex
	convergentIndexed bool
	blobIndex         map[string]blobIndexEntry
	plainPaths        map[string]string // plainHash -> plainPath (for external library files)
	onBlobIndexed     func(blobHash string)
}

func NewAvatarCache(dir string) (*AvatarCache, error) {
	if dir == "" {
		dir = filepath.Join(".", "cache", "client_avatars")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create client avatar cache dir: %w", err)
	}
	return &AvatarCache{
		dir: dir,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
		blobIndex:  make(map[string]blobIndexEntry),
		plainPaths: make(map[string]string),
	}, nil
}

// Dir returns the root directory of the avatar cache.
func (a *AvatarCache) Dir() string {
	if a == nil {
		return ""
	}
	return a.dir
}

func IsValidSHA256(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func ComputeSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (a *AvatarCache) Path(hash string) string {
	return filepath.Join(a.dir, hash+".vrm")
}

func (a *AvatarCache) HasLocal(hash string) bool {
	if !IsValidSHA256(hash) {
		return false
	}
	_, err := os.Stat(a.Path(hash))
	return err == nil
}

// SetOnBlobIndexed sets an optional callback invoked whenever a plaintext avatar is indexed
// under its convergent ciphertext blobHash (used by embedded server to purge redundant copies).
func (a *AvatarCache) SetOnBlobIndexed(fn func(blobHash string)) {
	a.mu.Lock()
	a.onBlobIndexed = fn
	a.mu.Unlock()
}

// EnableConvergentIndex enables automatic indexing of local plaintext VRM files into
// their convergent ciphertext blobHash and scans existing files in the client cache dir
// as well as all registered external model paths.
func (a *AvatarCache) EnableConvergentIndex() error {
	a.mu.Lock()
	a.convergentIndexed = true
	extPaths := make([]string, 0, len(a.plainPaths))
	for _, p := range a.plainPaths {
		if p != "" {
			extPaths = append(extPaths, p)
		}
	}
	a.mu.Unlock()

	for _, p := range extPaths {
		_, _, _ = a.IndexLocalFile(p)
	}

	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return err
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".vrm") {
			continue
		}
		hash := strings.TrimSuffix(de.Name(), ".vrm")
		if !IsValidSHA256(hash) {
			continue
		}
		_, _, _ = a.IndexLocalFile(a.Path(hash))
	}
	return nil
}

// IndexLocalFile indexes an arbitrary local plaintext VRM path by computing its convergent blobHash.
func (a *AvatarCache) IndexLocalFile(path string) (plainHash, blobHash string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	return a.indexPlainBytes(path, data)
}

func (a *AvatarCache) indexPlainBytes(path string, data []byte) (plainHash, blobHash string, err error) {
	plainHash, blobHash, ct, err := vrmcrypto.ConvergentCiphertextFromPlain(data)
	if err != nil {
		return "", "", err
	}
	a.mu.Lock()
	a.blobIndex[blobHash] = blobIndexEntry{
		plainPath:  path,
		cipherSize: int64(len(ct)),
	}
	a.plainPaths[plainHash] = path
	cb := a.onBlobIndexed
	a.mu.Unlock()

	if cb != nil {
		cb(blobHash)
	}
	return plainHash, blobHash, nil
}

// RegisterExternalPath records plainHash -> sourcePath and, if convergent indexing is active,
// also updates the blobIndex so embedded server serves directly without copying into cache dir.
func (a *AvatarCache) RegisterExternalPath(plainHash, sourcePath string) {
	plainHash = strings.ToLower(strings.TrimSpace(plainHash))
	sourcePath = strings.TrimSpace(sourcePath)
	if !IsValidSHA256(plainHash) || sourcePath == "" {
		return
	}
	a.mu.Lock()
	a.plainPaths[plainHash] = sourcePath
	indexed := a.convergentIndexed
	a.mu.Unlock()
	if indexed {
		_, _, _ = a.IndexLocalFile(sourcePath)
	}
}

// UnindexExternalPath removes path from the in-memory index (only if it is an external path,
// never touching files inside client_avatars/). Does NOT delete any file on disk.
func (a *AvatarCache) UnindexExternalPath(sourcePath string) {
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath == "" {
		return
	}
	absDir, _ := filepath.Abs(a.dir)
	absSrc, _ := filepath.Abs(sourcePath)
	if absDir != "" && strings.HasPrefix(strings.ToLower(absSrc), strings.ToLower(absDir)) {
		return
	}
	a.mu.Lock()
	for bh, entry := range a.blobIndex {
		if entry.plainPath == sourcePath {
			delete(a.blobIndex, bh)
		}
	}
	for ph, p := range a.plainPaths {
		if p == sourcePath {
			delete(a.plainPaths, ph)
		}
	}
	a.mu.Unlock()
}

// HasPlainAccessible checks whether plainHash can be read from an external sourcePath or cache dir.
func (a *AvatarCache) HasPlainAccessible(plainHash string) bool {
	plainHash = strings.ToLower(strings.TrimSpace(plainHash))
	if !IsValidSHA256(plainHash) {
		return false
	}
	a.mu.RLock()
	extPath := a.plainPaths[plainHash]
	a.mu.RUnlock()
	if extPath != "" {
		if _, err := os.Stat(extPath); err == nil {
			return true
		}
	}
	return a.HasLocal(plainHash)
}

// ReadPlainByPathOrHash reads raw VRM bytes from sourcePath (or registered external path),
// falling back to client_avatars/<plainHash>.vrm.
func (a *AvatarCache) ReadPlainByPathOrHash(plainHash, sourcePath string) ([]byte, error) {
	plainHash = strings.ToLower(strings.TrimSpace(plainHash))
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath == "" && plainHash != "" {
		a.mu.RLock()
		sourcePath = a.plainPaths[plainHash]
		a.mu.RUnlock()
	}
	if sourcePath != "" {
		if data, err := os.ReadFile(sourcePath); err == nil {
			if plainHash == "" || ComputeSHA256(data) == plainHash {
				return data, nil
			}
		}
	}
	if IsValidSHA256(plainHash) {
		return os.ReadFile(a.Path(plainHash))
	}
	return nil, os.ErrNotExist
}

// OpenPlainByPathOrHash opens a seekable *os.File handle to a local plaintext VRM from sourcePath
// (or registered external path), falling back to client_avatars/<plainHash>.vrm without reading
// the entire VRM binary into memory.
func (a *AvatarCache) OpenPlainByPathOrHash(plainHash, sourcePath string) (*os.File, error) {
	plainHash = strings.ToLower(strings.TrimSpace(plainHash))
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath == "" && plainHash != "" {
		a.mu.RLock()
		sourcePath = a.plainPaths[plainHash]
		a.mu.RUnlock()
	}
	if sourcePath != "" {
		if f, err := os.Open(sourcePath); err == nil {
			if info, sErr := f.Stat(); sErr == nil && !info.IsDir() {
				return f, nil
			}
			_ = f.Close()
		}
	}
	if IsValidSHA256(plainHash) {
		if f, err := os.Open(a.Path(plainHash)); err == nil {
			if info, sErr := f.Stat(); sErr == nil && !info.IsDir() {
				return f, nil
			}
			_ = f.Close()
		}
	}
	return nil, os.ErrNotExist
}

// SharedPlainCount returns the number of locally indexed plaintext avatars available to an embedded server.
func (a *AvatarCache) SharedPlainCount() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.blobIndex)
}

// HasConvergentBlob checks whether blobHash maps to an existing local plaintext VRM file.
func (a *AvatarCache) HasConvergentBlob(blobHash string) (int64, bool) {
	blobHash = strings.ToLower(strings.TrimSpace(blobHash))
	if !IsValidSHA256(blobHash) {
		return 0, false
	}
	a.mu.RLock()
	entry, ok := a.blobIndex[blobHash]
	a.mu.RUnlock()
	if !ok {
		return 0, false
	}
	if _, err := os.Stat(entry.plainPath); err != nil {
		a.mu.Lock()
		delete(a.blobIndex, blobHash)
		a.mu.Unlock()
		return 0, false
	}
	return entry.cipherSize, true
}

// ReadConvergentBlob reads the indexed plaintext VRM from disk and encrypts it deterministically in memory.
func (a *AvatarCache) ReadConvergentBlob(blobHash string) ([]byte, time.Time, bool, error) {
	blobHash = strings.ToLower(strings.TrimSpace(blobHash))
	if !IsValidSHA256(blobHash) {
		return nil, time.Time{}, false, ErrInvalidHash
	}
	a.mu.RLock()
	entry, ok := a.blobIndex[blobHash]
	a.mu.RUnlock()
	if !ok {
		return nil, time.Time{}, false, nil
	}
	info, err := os.Stat(entry.plainPath)
	if err != nil {
		a.mu.Lock()
		delete(a.blobIndex, blobHash)
		a.mu.Unlock()
		return nil, time.Time{}, false, nil
	}
	plain, err := os.ReadFile(entry.plainPath)
	if err != nil {
		return nil, time.Time{}, true, err
	}
	_, gotBlobHash, ct, err := vrmcrypto.ConvergentCiphertextFromPlain(plain)
	if err != nil {
		return nil, time.Time{}, true, err
	}
	if gotBlobHash != blobHash {
		a.mu.Lock()
		delete(a.blobIndex, blobHash)
		a.mu.Unlock()
		return nil, time.Time{}, false, nil
	}
	return ct, info.ModTime(), true, nil
}

// SaveLocal writes raw VRM bytes into the local disk cache and returns its SHA-256 hash.
func (a *AvatarCache) SaveLocal(data []byte) (string, string, error) {
	hash := ComputeSHA256(data)
	target := a.Path(hash)
	if _, err := os.Stat(target); err == nil {
		a.mu.RLock()
		indexed := a.convergentIndexed
		a.mu.RUnlock()
		if indexed {
			_, _, _ = a.indexPlainBytes(target, data)
		}
		return hash, target, nil
	}
	tmp, err := os.CreateTemp(a.dir, ".local-*.tmp")
	if err != nil {
		return "", "", err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if _, statErr := os.Stat(target); statErr == nil {
			_ = os.Remove(tmpPath)
			a.mu.RLock()
			indexed := a.convergentIndexed
			a.mu.RUnlock()
			if indexed {
				_, _, _ = a.indexPlainBytes(target, data)
			}
			return hash, target, nil
		}
		_ = os.Remove(tmpPath)
		return "", "", err
	}
	a.mu.RLock()
	indexed := a.convergentIndexed
	a.mu.RUnlock()
	if indexed {
		_, _, _ = a.indexPlainBytes(target, data)
	}
	return hash, target, nil
}

// EnsureUploaded saves data locally, checks the server via HEAD, and only PUTs on a cache miss.
func (a *AvatarCache) EnsureUploaded(ctx context.Context, serverHTTPBase string, data []byte) (hash string, uploaded bool, err error) {
	hash, _, err = a.SaveLocal(data)
	if err != nil {
		return "", false, err
	}
	return a.ensureUploadedHash(ctx, serverHTTPBase, hash, data)
}

// EnsureUploadedRemoteOnly checks the server via HEAD and PUTs on a cache miss WITHOUT writing
// the blob to local disk (used for encrypted blobs when plaintext is already cached locally).
func (a *AvatarCache) EnsureUploadedRemoteOnly(ctx context.Context, serverHTTPBase string, data []byte) (hash string, uploaded bool, err error) {
	hash = ComputeSHA256(data)
	return a.ensureUploadedHash(ctx, serverHTTPBase, hash, data)
}

func (a *AvatarCache) ensureUploadedHash(ctx context.Context, serverHTTPBase, hash string, data []byte) (string, bool, error) {
	url := fmt.Sprintf("%s/api/v1/avatars/%s", strings.TrimRight(serverHTTPBase, "/"), hash)

	headReq, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return "", false, err
	}
	headResp, err := a.httpClient.Do(headReq)
	if err != nil {
		return "", false, fmt.Errorf("HEAD avatar: %w", err)
	}
	_ = headResp.Body.Close()
	if headResp.StatusCode == http.StatusOK {
		return hash, false, nil
	}

	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(data))
	if err != nil {
		return "", false, err
	}
	putReq.Header.Set("Content-Type", "application/octet-stream")
	putReq.ContentLength = int64(len(data))

	putResp, err := a.httpClient.Do(putReq)
	if err != nil {
		return "", false, fmt.Errorf("PUT avatar: %w", err)
	}
	defer putResp.Body.Close()

	if putResp.StatusCode != http.StatusCreated && putResp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(putResp.Body, 512))
		return "", false, fmt.Errorf("PUT avatar failed (%d): %s", putResp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return hash, putResp.StatusCode == http.StatusCreated, nil
}

// FetchBytes downloads a verified avatar blob into memory without saving ciphertext to disk.
func (a *AvatarCache) FetchBytes(ctx context.Context, serverHTTPBase, hash string) ([]byte, error) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if !IsValidSHA256(hash) {
		return nil, ErrInvalidHash
	}
	url := fmt.Sprintf("%s/api/v1/avatars/%s", strings.TrimRight(serverHTTPBase, "/"), hash)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET avatar: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET avatar %s returned %d", hash[:12], resp.StatusCode)
	}
	const maxDownloadBytes = 128 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDownloadBytes {
		return nil, errors.New("downloaded avatar exceeds safety limit")
	}
	if ComputeSHA256(data) != hash {
		return nil, ErrDownloadHashFailed
	}
	return data, nil
}

// EnsureDownloaded returns the local cached file path for hash, downloading from server on cache miss.
func (a *AvatarCache) EnsureDownloaded(ctx context.Context, serverHTTPBase, hash string) (path string, cacheHit bool, err error) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if !IsValidSHA256(hash) {
		return "", false, ErrInvalidHash
	}
	target := a.Path(hash)
	if _, err := os.Stat(target); err == nil {
		return target, true, nil
	}

	url := fmt.Sprintf("%s/api/v1/avatars/%s", strings.TrimRight(serverHTTPBase, "/"), hash)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", false, err
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("GET avatar: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("GET avatar %s returned %d", hash[:12], resp.StatusCode)
	}

	tmp, err := os.CreateTemp(a.dir, ".dl-*.tmp")
	if err != nil {
		return "", false, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), resp.Body); err != nil {
		return "", false, err
	}
	if err := tmp.Close(); err != nil {
		return "", false, err
	}
	if hex.EncodeToString(hasher.Sum(nil)) != hash {
		return "", false, ErrDownloadHashFailed
	}

	if err := os.Rename(tmpPath, target); err != nil {
		if _, statErr := os.Stat(target); statErr == nil {
			_ = os.Remove(tmpPath)
			cleanup = false
			return target, true, nil
		}
		return "", false, err
	}
	cleanup = false
	return target, false, nil
}
