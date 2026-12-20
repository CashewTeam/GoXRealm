package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	vrmcrypto "vrmlanserver/src/shared/crypto"
)

// WorldAssetProgress describes streaming download/decryption progress for a world .glb asset.
type WorldAssetProgress struct {
	Hash       string `json:"hash"`
	Phase      string `json:"phase"` // "checking" | "downloading" | "verifying" | "decrypting" | "ready" | "error"
	BytesDone  int64  `json:"bytesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	Percent    int    `json:"percent"`
	LocalPath  string `json:"localPath,omitempty"`
	CacheHit   bool   `json:"cacheHit,omitempty"`
	Error      string `json:"error,omitempty"`
}

var worldTmpSeq atomic.Uint64

var worldStreamHTTPClient = &http.Client{
	Timeout: AssetDownloadTimeout,
	Transport: withServerRoutes(&http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ResponseHeaderTimeout: 15 * time.Second,
	}),
}

func worldCacheRootDir(avatarCacheDir string) string {
	clean := filepath.Clean(strings.TrimSpace(avatarCacheDir))
	if clean == "" || clean == "." {
		return filepath.Join(".", "cache", "worlds")
	}
	base := strings.ToLower(filepath.Base(clean))
	if base == "avatars" || base == "client_avatars" {
		return filepath.Join(filepath.Dir(clean), "worlds")
	}
	return filepath.Join(clean, "worlds")
}

// CheckLocalWorldGLB resolves ivMeta with c.roomKey and checks whether the decrypted .glb already exists on disk.
// Returns (plainHashHex, localPath, hit, err). If hit is true, localPath points to an existing cached .glb file.
func (c *Client) CheckLocalWorldGLB(hash string, ivMeta string) (plainHashHex string, localPath string, hit bool, err error) {
	h := strings.ToLower(strings.TrimSpace(hash))
	if !IsValidSHA256(h) {
		return "", "", false, errors.New("world asset hash must be 64 lowercase hex characters")
	}
	c.mu.RLock()
	cache := c.avatarCache
	roomKey := append([]byte(nil), c.roomKey...)
	c.mu.RUnlock()
	if cache == nil {
		return "", "", false, errors.New("avatar/world cache not initialized")
	}
	if len(roomKey) != vrmcrypto.KeySize {
		return "", "", false, errors.New("room key unavailable to decrypt world asset")
	}
	_, plainHex, ok, err := vrmcrypto.UnsealConvergentChunkedPlainHash(roomKey, ivMeta)
	if err != nil {
		return "", "", false, fmt.Errorf("unseal world key failed: %w", err)
	}
	if !ok || !IsValidSHA256(plainHex) {
		return "", "", false, errors.New("missing or unsupported world asset key envelope")
	}
	root := worldCacheRootDir(cache.Dir())
	plainPath := filepath.Join(root, "plain", plainHex+".glb")
	if st, statErr := os.Stat(plainPath); statErr == nil && !st.IsDir() && st.Size() > 0 {
		return plainHex, plainPath, true, nil
	}
	return plainHex, plainPath, false, nil
}

// EnsureWorldAsset streams the encrypted VRMCHNK1 world .glb blob from the connected server,
// verifies its ciphertext SHA-256 against hash, decrypts it with the unsealed plaintext key,
// and stores the plaintext .glb atomically in the local world cache.
func (c *Client) EnsureWorldAsset(
	ctx context.Context,
	hash string,
	ivMeta string,
	expectedSize int64,
	onProgress func(WorldAssetProgress),
) (localPath string, cacheHit bool, err error) {
	h := strings.ToLower(strings.TrimSpace(hash))
	emit := func(p WorldAssetProgress) {
		p.Hash = h
		if onProgress != nil {
			onProgress(p)
		}
	}
	fail := func(cause error) (string, bool, error) {
		emit(WorldAssetProgress{
			Phase:      "error",
			BytesTotal: expectedSize,
			Error:      cause.Error(),
		})
		return "", false, cause
	}

	if !IsValidSHA256(h) {
		return fail(errors.New("world asset hash must be 64 lowercase hex characters"))
	}
	emit(WorldAssetProgress{Phase: "checking", BytesTotal: expectedSize, Percent: 0})

	c.mu.RLock()
	cache := c.avatarCache
	httpBase := c.serverBase
	roomKey := append([]byte(nil), c.roomKey...)
	c.mu.RUnlock()
	if cache == nil {
		return fail(errors.New("avatar/world cache not initialized"))
	}
	if len(roomKey) != vrmcrypto.KeySize {
		return fail(errors.New("room key unavailable to decrypt world asset"))
	}

	plainSum, plainHex, ok, err := vrmcrypto.UnsealConvergentChunkedPlainHash(roomKey, ivMeta)
	if err != nil {
		return fail(fmt.Errorf("unseal world key failed: %w", err))
	}
	if !ok || !IsValidSHA256(plainHex) {
		return fail(errors.New("missing or unsupported world asset key envelope"))
	}

	root := worldCacheRootDir(cache.Dir())
	plainDir := filepath.Join(root, "plain")
	cipherDir := filepath.Join(root, "cipher")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(cipherDir, 0o755); err != nil {
		return fail(err)
	}

	plainPath := filepath.Join(plainDir, plainHex+".glb")
	if st, statErr := os.Stat(plainPath); statErr == nil && !st.IsDir() && st.Size() > 0 {
		emit(WorldAssetProgress{
			Phase:      "ready",
			BytesDone:  st.Size(),
			BytesTotal: st.Size(),
			Percent:    100,
			LocalPath:  plainPath,
			CacheHit:   true,
		})
		return plainPath, true, nil
	}

	if httpBase == "" {
		return fail(errors.New("not connected to server"))
	}

	seq := worldTmpSeq.Add(1)
	cipherTmp := filepath.Join(cipherDir, fmt.Sprintf("%s.tmp.%d.%d", h, os.Getpid(), seq))
	plainTmp := filepath.Join(plainDir, fmt.Sprintf("%s.glb.tmp.%d.%d", plainHex, os.Getpid(), seq))
	defer func() {
		_ = os.Remove(cipherTmp)
		if err != nil {
			_ = os.Remove(plainTmp)
		}
	}()

	url := strings.TrimRight(httpBase, "/") + "/api/v1/worlds/" + h
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fail(err)
	}
	resp, err := worldStreamHTTPClient.Do(req)
	if err != nil {
		return fail(fmt.Errorf("download world failed: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("download world http %d", resp.StatusCode))
	}

	totalBytes := resp.ContentLength
	if totalBytes <= 0 {
		totalBytes = expectedSize
	}

	cf, err := os.OpenFile(cipherTmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fail(err)
	}
	cipherHasher := sha256.New()
	mw := io.MultiWriter(cf, cipherHasher)
	buf := make([]byte, 256*1024)
	var downloaded int64
	lastEmitTime := time.Now()
	var lastEmitBytes int64

	emit(WorldAssetProgress{
		Phase:      "downloading",
		BytesDone:  0,
		BytesTotal: totalBytes,
		Percent:    0,
	})

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := mw.Write(buf[:n]); wErr != nil {
				_ = cf.Close()
				return fail(wErr)
			}
			downloaded += int64(n)
			now := time.Now()
			if downloaded-lastEmitBytes >= 256*1024 || now.Sub(lastEmitTime) >= 120*time.Millisecond {
				pct := 0
				if totalBytes > 0 {
					pct = int((downloaded * 90) / totalBytes)
					if pct > 90 {
						pct = 90
					}
				}
				emit(WorldAssetProgress{
					Phase:      "downloading",
					BytesDone:  downloaded,
					BytesTotal: totalBytes,
					Percent:    pct,
				})
				lastEmitTime = now
				lastEmitBytes = downloaded
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = cf.Close()
			return fail(fmt.Errorf("download interrupted: %w", readErr))
		}
	}
	if err := cf.Close(); err != nil {
		return fail(err)
	}

	emit(WorldAssetProgress{
		Phase:      "verifying",
		BytesDone:  downloaded,
		BytesTotal: downloaded,
		Percent:    92,
	})
	gotHash := hex.EncodeToString(cipherHasher.Sum(nil))
	if gotHash != h {
		return fail(fmt.Errorf("world ciphertext sha256 mismatch: got %s want %s", gotHash, h))
	}

	emit(WorldAssetProgress{
		Phase:      "decrypting",
		BytesDone:  downloaded,
		BytesTotal: downloaded,
		Percent:    95,
	})
	srcFile, err := os.Open(cipherTmp)
	if err != nil {
		return fail(err)
	}
	dstFile, err := os.OpenFile(plainTmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = srcFile.Close()
		return fail(err)
	}
	_, decErr := vrmcrypto.DecryptStreamConvergent(srcFile, plainSum, dstFile)
	_ = srcFile.Close()
	closeErr := dstFile.Close()
	if decErr != nil {
		return fail(fmt.Errorf("decrypt world failed: %w", decErr))
	}
	if closeErr != nil {
		return fail(closeErr)
	}

	_ = os.Remove(plainPath)
	if err := os.Rename(plainTmp, plainPath); err != nil {
		return fail(err)
	}

	emit(WorldAssetProgress{
		Phase:      "ready",
		BytesDone:  downloaded,
		BytesTotal: downloaded,
		Percent:    100,
		LocalPath:  plainPath,
		CacheHit:   false,
	})
	return plainPath, false, nil
}
