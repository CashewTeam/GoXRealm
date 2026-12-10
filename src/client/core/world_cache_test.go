package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	vrmcrypto "vrmlanserver/src/shared/crypto"
)

func TestClientEnsureWorldAssetDownloadDecryptCacheHitAndHashVerify(t *testing.T) {
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "avatars")
	srcPath := filepath.Join(tmp, "sample.glb")
	plainPayload := append([]byte("glTF\x02\x00\x00\x00"), bytes.Repeat([]byte("GODOT-USDZ-WORLD-DATA-"), 20000)...)
	if err := os.WriteFile(srcPath, plainPayload, 0o644); err != nil {
		t.Fatalf("write plain glb: %v", err)
	}

	cipherTmp := filepath.Join(tmp, "sample.enc")
	_, blobHash, plainSize, cipherSize, err := vrmcrypto.EncryptFileConvergentChunked(srcPath, cipherTmp, vrmcrypto.DefaultChunkSize)
	if err != nil {
		t.Fatalf("EncryptFileConvergentChunked: %v", err)
	}
	if plainSize != int64(len(plainPayload)) || cipherSize <= 0 {
		t.Fatalf("unexpected sizes: plain=%d cipher=%d", plainSize, cipherSize)
	}
	cipherBytes, err := os.ReadFile(cipherTmp)
	if err != nil {
		t.Fatalf("read cipherTmp: %v", err)
	}
	plainSum := sha256.Sum256(plainPayload)

	roomKey := make([]byte, vrmcrypto.KeySize)
	if _, err := rand.Read(roomKey); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	ivMeta, err := vrmcrypto.SealConvergentChunkedPlainHash(roomKey, plainSum)
	if err != nil {
		t.Fatalf("SealConvergentChunkedPlainHash: %v", err)
	}

	var serveCorrupt bool
	var downloads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/worlds/"+blobHash {
			http.NotFound(w, r)
			return
		}
		downloads++
		payload := cipherBytes
		if serveCorrupt {
			corrupted := append([]byte(nil), cipherBytes...)
			corrupted[len(corrupted)-1] ^= 0xff
			payload = corrupted
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	client := NewClient(Callbacks{})
	if err := client.SetAvatarCacheDir(cacheDir); err != nil {
		t.Fatalf("SetAvatarCacheDir: %v", err)
	}
	client.mu.Lock()
	client.serverBase = srv.URL
	client.roomKey = roomKey
	client.mu.Unlock()

	var phases []string
	localPath, cacheHit, err := client.EnsureWorldAsset(context.Background(), blobHash, ivMeta, cipherSize, func(p WorldAssetProgress) {
		if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
			phases = append(phases, p.Phase)
		}
	})
	if err != nil {
		t.Fatalf("EnsureWorldAsset first call: %v", err)
	}
	if cacheHit {
		t.Fatal("expected first EnsureWorldAsset call to download (cacheHit=false)")
	}
	gotBytes, err := os.ReadFile(localPath)
	if err != nil || !bytes.Equal(gotBytes, plainPayload) {
		t.Fatalf("decrypted local file mismatch (err=%v len=%d)", err, len(gotBytes))
	}
	if downloads != 1 || len(phases) < 3 || phases[len(phases)-1] != "ready" {
		t.Fatalf("unexpected download stats: downloads=%d phases=%v", downloads, phases)
	}

	// Second call must hit local plaintext cache without any HTTP request!
	localPath2, cacheHit2, err := client.EnsureWorldAsset(context.Background(), blobHash, ivMeta, cipherSize, nil)
	if err != nil {
		t.Fatalf("EnsureWorldAsset second call: %v", err)
	}
	if !cacheHit2 || localPath2 != localPath || downloads != 1 {
		t.Fatalf("expected instant cache hit without HTTP call: hit=%v path=%q downloads=%d", cacheHit2, localPath2, downloads)
	}

	// Corrupted download on missing cache must fail SHA-256 verification
	_ = os.Remove(localPath)
	serveCorrupt = true
	if _, _, err := client.EnsureWorldAsset(context.Background(), blobHash, ivMeta, cipherSize, nil); err == nil {
		t.Fatal("expected corrupted ciphertext download to fail verification")
	}
}
