package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
	"time"
)

func TestAvatarStorePruneExpiredAndPurgeUnused(t *testing.T) {
	dir := t.TempDir()
	activeHash := ""

	store, err := NewAvatarStore(dir, 10*1024*1024, 100*1024*1024, func() map[string]struct{} {
		m := make(map[string]struct{})
		if activeHash != "" {
			m[activeHash] = struct{}{}
		}
		return m
	}, nil)
	if err != nil {
		t.Fatalf("new avatar store: %v", err)
	}

	putBlob := func(tag string) string {
		data := bytes.Repeat([]byte(tag), 256)
		sum := sha256.Sum256(data)
		h := hex.EncodeToString(sum[:])
		if _, _, err := store.Put(h, bytes.NewReader(data)); err != nil {
			t.Fatalf("put %s: %v", tag, err)
		}
		return h
	}

	hActive := putBlob("ACTIVE-AVATAR-")
	hOldUnused := putBlob("OLD-UNUSED-AVATAR-")
	hFreshUnused := putBlob("FRESH-UNUSED-AVATAR-")
	activeHash = hActive

	// Backdate hActive and hOldUnused by 10 days; set TTL = 7 days
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	store.mu.Lock()
	store.entries[hActive].lastAccess = oldTime
	store.entries[hOldUnused].lastAccess = oldTime
	store.mu.Unlock()
	_ = os.Chtimes(store.filePath(hActive), oldTime, oldTime)
	_ = os.Chtimes(store.filePath(hOldUnused), oldTime, oldTime)

	store.SetTTL(7 * 24 * time.Hour)
	removed, freed := store.PruneExpired()
	if removed != 1 || freed <= 0 {
		t.Fatalf("expected 1 expired unused avatar pruned, got removed=%d freed=%d", removed, freed)
	}
	if _, ok := store.Has(hOldUnused); ok {
		t.Fatal("expected hOldUnused to be deleted by PruneExpired")
	}
	if _, ok := store.Has(hActive); !ok {
		t.Fatal("expected active avatar to be protected from PruneExpired")
	}
	if _, ok := store.Has(hFreshUnused); !ok {
		t.Fatal("expected fresh unused avatar to remain after PruneExpired")
	}

	// PurgeUnused should remove hFreshUnused while still protecting hActive
	purged, purgedBytes := store.PurgeUnused()
	if purged != 1 || purgedBytes <= 0 {
		t.Fatalf("expected 1 unused avatar purged, got purged=%d bytes=%d", purged, purgedBytes)
	}
	if cnt, _ := store.Stats(); cnt != 1 {
		t.Fatalf("expected only active avatar remaining (count=1), got %d", cnt)
	}
}
