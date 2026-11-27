package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"
	"time"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestAvatarStorePutHasOpenAndLRU(t *testing.T) {
	dir := t.TempDir()
	inUse := map[string]struct{}{}

	store, err := NewAvatarStore(dir, 1024, 1500, func() map[string]struct{} {
		cp := make(map[string]struct{}, len(inUse))
		for k := range inUse {
			cp[k] = struct{}{}
		}
		return cp
	}, nil)
	if err != nil {
		t.Fatalf("new avatar store: %v", err)
	}

	a := bytes.Repeat([]byte("A"), 600)
	b := bytes.Repeat([]byte("B"), 600)
	c := bytes.Repeat([]byte("C"), 600)
	ha, hb, hc := sha256Hex(a), sha256Hex(b), sha256Hex(c)

	// Reject mismatched hash
	if _, _, err := store.Put(hb, bytes.NewReader(a)); !errors.Is(err, ErrAvatarHashMismatch) {
		t.Fatalf("expected hash mismatch, got %v", err)
	}
	// Reject oversized file
	oversized := bytes.Repeat([]byte("X"), 1025)
	if _, _, err := store.Put(sha256Hex(oversized), bytes.NewReader(oversized)); !errors.Is(err, ErrAvatarTooLarge) {
		t.Fatalf("expected too large, got %v", err)
	}

	// Put A and deduplicate second put
	created, size, err := store.Put(ha, bytes.NewReader(a))
	if err != nil || !created || size != 600 {
		t.Fatalf("put A failed: created=%v size=%d err=%v", created, size, err)
	}
	created, _, err = store.Put(ha, bytes.NewReader(a))
	if err != nil || created {
		t.Fatalf("expected dedup hit for A, got created=%v err=%v", created, err)
	}

	time.Sleep(15 * time.Millisecond)
	// Put B, mark A as in-use so LRU must evict B instead of A when C arrives (total 1800 > 1500)
	inUse[ha] = struct{}{}
	if _, _, err := store.Put(hb, bytes.NewReader(b)); err != nil {
		t.Fatalf("put B: %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	if _, _, err := store.Put(hc, bytes.NewReader(c)); err != nil {
		t.Fatalf("put C: %v", err)
	}

	if _, ok := store.Has(ha); !ok {
		t.Fatalf("expected in-use avatar A to be retained")
	}
	if _, ok := store.Has(hb); ok {
		t.Fatalf("expected unused avatar B to be evicted by LRU")
	}
	if _, ok := store.Has(hc); !ok {
		t.Fatalf("expected newly added avatar C to be present")
	}

	// Verify Open reads exact bytes
	f, sz, _, err := store.Open(hc)
	if err != nil {
		t.Fatalf("open C: %v", err)
	}
	defer f.Close()
	got, _ := io.ReadAll(f)
	if sz != 600 || !bytes.Equal(got, c) {
		t.Fatalf("read C mismatch: len=%d", len(got))
	}
}
