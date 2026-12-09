package crypto

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestChunkedConvergentEncryptDecryptRoundTripAndDeterminism(t *testing.T) {
	sizes := []int{
		0,
		1,
		4095,
		4096,       // exact chunk boundary (with 4 KiB chunkSize)
		4097,       // 2 chunks
		4096*3 + 7, // 4 chunks
	}
	const testChunkSize uint32 = 4096

	for _, sz := range sizes {
		plain := make([]byte, sz)
		if sz > 0 {
			if _, err := rand.Read(plain); err != nil {
				t.Fatalf("rand.Read(%d): %v", sz, err)
			}
		}
		plainSum := sha256.Sum256(plain)

		var encA, encB bytes.Buffer
		hashA, nA, err := EncryptStreamConvergent(bytes.NewReader(plain), int64(sz), plainSum, &encA, testChunkSize)
		if err != nil {
			t.Fatalf("encryptA(sz=%d): %v", sz, err)
		}
		hashB, nB, err := EncryptStreamConvergent(bytes.NewReader(plain), int64(sz), plainSum, &encB, testChunkSize)
		if err != nil {
			t.Fatalf("encryptB(sz=%d): %v", sz, err)
		}
		if hashA != hashB || nA != nB || !bytes.Equal(encA.Bytes(), encB.Bytes()) {
			t.Fatalf("expected deterministic convergent output for sz=%d", sz)
		}
		wantLen := ChunkedCipherSize(int64(sz), testChunkSize)
		if nA != wantLen || int64(encA.Len()) != wantLen {
			t.Fatalf("size mismatch for sz=%d: got %d/%d want %d", sz, nA, encA.Len(), wantLen)
		}
		actualBlobSum := sha256.Sum256(encA.Bytes())
		if hex.EncodeToString(actualBlobSum[:]) != hashA {
			t.Fatalf("blob hash mismatch for sz=%d", sz)
		}

		var dec bytes.Buffer
		decSize, err := DecryptStreamConvergent(bytes.NewReader(encA.Bytes()), plainSum, &dec)
		if err != nil {
			t.Fatalf("decrypt(sz=%d): %v", sz, err)
		}
		if decSize != int64(sz) || !bytes.Equal(dec.Bytes(), plain) {
			t.Fatalf("decrypted content mismatch for sz=%d", sz)
		}
	}
}

func TestChunkedConvergentTamperAndWrongKeyRejection(t *testing.T) {
	const chunkSize uint32 = 4096
	plain := make([]byte, chunkSize*2+123)
	_, _ = rand.Read(plain)
	plainSum := sha256.Sum256(plain)

	var enc bytes.Buffer
	if _, _, err := EncryptStreamConvergent(bytes.NewReader(plain), int64(len(plain)), plainSum, &enc, chunkSize); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	cipherBytes := enc.Bytes()

	// 1. Corrupt header magic
	badMagic := append([]byte(nil), cipherBytes...)
	badMagic[0] ^= 0xFF
	if _, err := DecryptStreamConvergent(bytes.NewReader(badMagic), plainSum, &bytes.Buffer{}); err == nil {
		t.Fatal("expected bad magic to fail")
	}

	// 2. Corrupt payload byte in chunk 1
	badPayload := append([]byte(nil), cipherBytes...)
	badPayload[ChunkedHeaderSize+int(chunkSize)+GCMTagSize+10] ^= 0x01
	if _, err := DecryptStreamConvergent(bytes.NewReader(badPayload), plainSum, &bytes.Buffer{}); err == nil {
		t.Fatal("expected corrupted chunk payload to fail")
	}

	// 3. Swap chunk 0 and chunk 1 (nonce index binding must catch swap)
	swapped := append([]byte(nil), cipherBytes...)
	cLen := int(chunkSize) + GCMTagSize
	c0 := append([]byte(nil), swapped[ChunkedHeaderSize:ChunkedHeaderSize+cLen]...)
	c1 := append([]byte(nil), swapped[ChunkedHeaderSize+cLen:ChunkedHeaderSize+2*cLen]...)
	copy(swapped[ChunkedHeaderSize:ChunkedHeaderSize+cLen], c1)
	copy(swapped[ChunkedHeaderSize+cLen:ChunkedHeaderSize+2*cLen], c0)
	if _, err := DecryptStreamConvergent(bytes.NewReader(swapped), plainSum, &bytes.Buffer{}); err == nil {
		t.Fatal("expected swapped chunks to fail GCM authentication")
	}

	// 4. Truncated stream
	if _, err := DecryptStreamConvergent(bytes.NewReader(cipherBytes[:len(cipherBytes)-1]), plainSum, &bytes.Buffer{}); err == nil {
		t.Fatal("expected truncated stream to fail")
	}

	// 5. Trailing garbage byte
	withExtra := append(append([]byte(nil), cipherBytes...), 0x00)
	if _, err := DecryptStreamConvergent(bytes.NewReader(withExtra), plainSum, &bytes.Buffer{}); err == nil {
		t.Fatal("expected trailing garbage to fail")
	}

	// 6. Wrong plainSum
	wrongSum := plainSum
	wrongSum[0] ^= 0xFF
	if _, err := DecryptStreamConvergent(bytes.NewReader(cipherBytes), wrongSum, &bytes.Buffer{}); err == nil {
		t.Fatal("expected wrong plainSum to fail")
	}
}

func TestChunkedSealUnsealRoomKeyAndPSK(t *testing.T) {
	roomKey, _ := GenerateRandomKey()
	otherRoomKey, _ := GenerateRandomKey()
	plainSum := sha256.Sum256([]byte("sample-usdz-content"))

	v2c, err := SealConvergentChunkedPlainHash(roomKey, plainSum)
	if err != nil {
		t.Fatalf("seal v2c: %v", err)
	}
	gotSum, gotHex, ok, err := UnsealConvergentChunkedPlainHash(roomKey, v2c)
	if err != nil || !ok || gotSum != plainSum || gotHex != hex.EncodeToString(plainSum[:]) {
		t.Fatalf("unseal v2c failed: ok=%v err=%v", ok, err)
	}
	if _, _, _, err := UnsealConvergentChunkedPlainHash(otherRoomKey, v2c); err == nil {
		t.Fatal("expected wrong roomKey to fail unseal v2c")
	}

	v2p, err := SealConvergentPskPlainHash("secret-pass", plainSum)
	if err != nil {
		t.Fatalf("seal v2p: %v", err)
	}
	gotSum, gotHex, ok, err = UnsealConvergentPskPlainHash("secret-pass", v2p)
	if err != nil || !ok || gotSum != plainSum || gotHex != hex.EncodeToString(plainSum[:]) {
		t.Fatalf("unseal v2p failed: ok=%v err=%v", ok, err)
	}
	if _, _, _, err := UnsealConvergentPskPlainHash("wrong-pass", v2p); err == nil {
		t.Fatal("expected wrong password to fail unseal v2p")
	}
}

func TestEncryptDecryptFileConvergentChunked(t *testing.T) {
	tmp := t.TempDir()
	srcPath := filepath.Join(tmp, "scene.usdz")
	encPath := filepath.Join(tmp, "scene.vrmw")
	decPath := filepath.Join(tmp, "scene_out.usdz")

	plain := make([]byte, 2*1024*1024+513) // > 2 MiB (3 default 1 MiB chunks)
	_, _ = rand.Read(plain)
	if err := os.WriteFile(srcPath, plain, 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	plainHex, blobHex, plainSize, cipherSize, err := EncryptFileConvergentChunked(srcPath, encPath, DefaultChunkSize)
	if err != nil {
		t.Fatalf("EncryptFileConvergentChunked: %v", err)
	}
	if plainSize != int64(len(plain)) || cipherSize != ChunkedCipherSize(plainSize, DefaultChunkSize) || len(blobHex) != 64 {
		t.Fatalf("unexpected metadata: plain=%d cipher=%d blob=%s", plainSize, cipherSize, blobHex)
	}

	var plainSum [32]byte
	rawSum, _ := hex.DecodeString(plainHex)
	copy(plainSum[:], rawSum)

	gotSize, err := DecryptFileConvergentChunked(encPath, decPath, plainSum)
	if err != nil {
		t.Fatalf("DecryptFileConvergentChunked: %v", err)
	}
	if gotSize != plainSize {
		t.Fatalf("decrypted size mismatch: %d != %d", gotSize, plainSize)
	}
	gotPlain, err := os.ReadFile(decPath)
	if err != nil || !bytes.Equal(gotPlain, plain) {
		t.Fatalf("decrypted file content mismatch: err=%v", err)
	}
}
