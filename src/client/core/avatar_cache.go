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
	"time"
)

var (
	ErrInvalidHash        = errors.New("invalid sha256 avatar hash")
	ErrDownloadHashFailed = errors.New("downloaded avatar sha256 mismatch")
)

// AvatarCache manages local disk storage of VRM models indexed by SHA-256,
// shared across Desktop and Headless clients.
type AvatarCache struct {
	dir        string
	httpClient *http.Client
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
	}, nil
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

// SaveLocal writes raw VRM bytes into the local disk cache and returns its SHA-256 hash.
func (a *AvatarCache) SaveLocal(data []byte) (string, string, error) {
	hash := ComputeSHA256(data)
	target := a.Path(hash)
	if _, err := os.Stat(target); err == nil {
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
			return hash, target, nil
		}
		_ = os.Remove(tmpPath)
		return "", "", err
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
