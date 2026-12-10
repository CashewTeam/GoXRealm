package transport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"vrmlanserver/src/server/core"
	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

func TestHTTPWorldAndCoverStreamingAndStandaloneGuard(t *testing.T) {
	tmp := t.TempDir()

	// 1. Embedded server (EnableUSDWorlds = false) rejects /api/v1/worlds/* and USD room creation with 403.
	embCfg := core.DefaultConfig()
	embCfg.ListenAddr = "127.0.0.1:0"
	embCfg.AvatarCacheDir = filepath.Join(tmp, "emb_avatars")
	embCfg.EnableLANDiscovery = false
	embCore := core.NewServer(embCfg)
	embSrv := NewServer(embCore)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := embSrv.Start(ctx); err != nil {
		t.Fatalf("start embedded transport: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = embSrv.Stop(stopCtx)
		stopCancel()
	}()
	embBase := "http://" + embSrv.Addr()

	fakeHash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, url := range []string{
		embBase + "/api/v1/worlds/" + fakeHash,
		embBase + "/api/v1/worlds/" + fakeHash + "/info",
	} {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 on embedded server %s, got %d", url, resp.StatusCode)
		}
	}
	resp, err := http.Post(embBase+"/api/v1/rooms", "application/json", bytes.NewBufferString(`{"name":"NoUSD","worldType":2}`))
	if err != nil {
		t.Fatalf("POST /api/v1/rooms: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for USD room creation on embedded server, got %d", resp.StatusCode)
	}

	// 2. Standalone server (EnableUSDWorlds = true) serves encrypted USDZ with Content-Length + Range + Cover image.
	usdzPath := filepath.Join(tmp, "TestScene.usdz")
	usdzPlain := bytes.Repeat([]byte("USDZ-STREAM-PAYLOAD-CHUNK-TEST-"), 80000) // ~2.48 MB (3 chunks)
	if err := os.WriteFile(usdzPath, usdzPlain, 0o644); err != nil {
		t.Fatalf("write usdz: %v", err)
	}

	coverPath := filepath.Join(tmp, "room_cover.png")
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 255, G: 100, B: 50, A: 255})
	var coverBuf bytes.Buffer
	_ = png.Encode(&coverBuf, img)
	if err := os.WriteFile(coverPath, coverBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write cover: %v", err)
	}

	stdCfg := core.DefaultConfig()
	stdCfg.ListenAddr = "127.0.0.1:0"
	stdCfg.AvatarCacheDir = filepath.Join(tmp, "std_cache", "avatars")
	stdCfg.WorldCacheDir = filepath.Join(tmp, "std_cache", "worlds")
	stdCfg.CoverCacheDir = filepath.Join(tmp, "std_cache", "covers")
	stdCfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	stdCfg.EnableUSDWorlds = true
	stdCfg.EnableLANDiscovery = false

	stdCore := core.NewServer(stdCfg)
	created, err := stdCore.CreatePersistentRoom(core.PersistentRoomConfig{
		Name:      "HTTP USD Room",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
		CoverPath: coverPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom: %v", err)
	}

	stdSrv := NewServer(stdCore)
	if err := stdSrv.Start(ctx); err != nil {
		t.Fatalf("start standalone transport: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = stdSrv.Stop(stopCtx)
		stopCancel()
	}()
	base := "http://" + stdSrv.Addr()

	// GET /api/v1/rooms/{id}
	roomResp, err := http.Get(fmt.Sprintf("%s/api/v1/rooms/%d", base, created.RoomID))
	if err != nil {
		t.Fatalf("GET /api/v1/rooms/{id}: %v", err)
	}
	defer roomResp.Body.Close()
	if roomResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on room lookup, got %d", roomResp.StatusCode)
	}
	var roomInfo protocol.RoomInfo
	if err := json.NewDecoder(roomResp.Body).Decode(&roomInfo); err != nil {
		t.Fatalf("decode roomInfo: %v", err)
	}
	if roomInfo.WorldType != protocol.WorldTypeUSD || roomInfo.WorldAssetHash != created.WorldAssetHash || roomInfo.CoverHash != created.CoverHash {
		t.Fatalf("unexpected roomInfo: %+v", roomInfo)
	}

	// GET /api/v1/worlds/{hash}/info
	infoResp, err := http.Get(base + "/api/v1/worlds/" + created.WorldAssetHash + "/info")
	if err != nil {
		t.Fatalf("GET world info: %v", err)
	}
	defer infoResp.Body.Close()
	var worldInfo protocol.WorldAssetInfoResponse
	if err := json.NewDecoder(infoResp.Body).Decode(&worldInfo); err != nil {
		t.Fatalf("decode world info: %v", err)
	}
	if worldInfo.Format != core.WorldAssetFormatChunked || worldInfo.ChunkSize != vrmcrypto.DefaultChunkSize ||
		worldInfo.Size != created.WorldAssetSize || worldInfo.PlainHash == "" {
		t.Fatalf("unexpected worldInfo: %+v", worldInfo)
	}

	// HEAD /api/v1/worlds/{hash}
	headResp, err := http.Head(base + roomInfo.WorldAssetURL)
	if err != nil {
		t.Fatalf("HEAD world: %v", err)
	}
	_ = headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK ||
		headResp.Header.Get("Content-Length") != strconv.FormatInt(created.WorldAssetSize, 10) ||
		headResp.Header.Get("Accept-Ranges") != "bytes" ||
		headResp.Header.Get("X-World-Format") != core.WorldAssetFormatChunked {
		t.Fatalf("unexpected HEAD headers: status=%d hdr=%v", headResp.StatusCode, headResp.Header)
	}

	// Range GET /api/v1/worlds/{hash} (bytes 0-7 == "VRMCHNK1")
	rangeReq, _ := http.NewRequest(http.MethodGet, base+roomInfo.WorldAssetURL, nil)
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeResp, err := http.DefaultClient.Do(rangeReq)
	if err != nil {
		t.Fatalf("Range GET world: %v", err)
	}
	magicBytes, _ := io.ReadAll(rangeResp.Body)
	_ = rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent || string(magicBytes) != vrmcrypto.ChunkedMagic {
		t.Fatalf("expected 206 with VRMCHNK1 magic, got status=%d body=%q", rangeResp.StatusCode, string(magicBytes))
	}

	// Full streaming GET + SHA-256 verify + streaming chunked decrypt roundtrip
	dlResp, err := http.Get(base + roomInfo.WorldAssetURL)
	if err != nil {
		t.Fatalf("GET world: %v", err)
	}
	defer dlResp.Body.Close()
	if dlResp.ContentLength != created.WorldAssetSize {
		t.Fatalf("expected Content-Length=%d, got %d", created.WorldAssetSize, dlResp.ContentLength)
	}
	dlHash := sha256.New()
	var plainSum [32]byte
	rawPlainSum, _ := hex.DecodeString(worldInfo.PlainHash)
	copy(plainSum[:], rawPlainSum)

	var decrypted bytes.Buffer
	decLen, err := vrmcrypto.DecryptStreamConvergent(io.TeeReader(dlResp.Body, dlHash), plainSum, &decrypted)
	if err != nil {
		t.Fatalf("stream decrypt HTTP response: %v", err)
	}
	if hex.EncodeToString(dlHash.Sum(nil)) != created.WorldAssetHash {
		t.Fatal("downloaded encrypted blob hash mismatch")
	}
	if decLen != int64(len(usdzPlain)) || !bytes.Equal(decrypted.Bytes(), usdzPlain) {
		t.Fatalf("decrypted HTTP world mismatch: len=%d want=%d", decLen, len(usdzPlain))
	}

	// HEAD & GET /api/v1/covers/{hash}
	coverHead, err := http.Head(base + roomInfo.CoverURL)
	if err != nil {
		t.Fatalf("HEAD cover: %v", err)
	}
	_ = coverHead.Body.Close()
	if coverHead.StatusCode != http.StatusOK || coverHead.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("unexpected cover HEAD: status=%d ct=%q", coverHead.StatusCode, coverHead.Header.Get("Content-Type"))
	}

	coverGet, err := http.Get(base + roomInfo.CoverURL)
	if err != nil {
		t.Fatalf("GET cover: %v", err)
	}
	gotCoverBytes, _ := io.ReadAll(coverGet.Body)
	_ = coverGet.Body.Close()
	if coverGet.StatusCode != http.StatusOK || !bytes.Equal(gotCoverBytes, coverBuf.Bytes()) {
		t.Fatalf("cover GET content mismatch: status=%d len=%d", coverGet.StatusCode, len(gotCoverBytes))
	}

	// 3. Verify .bundle world headers (X-World-Asset-Kind, X-World-Scene-Name) and RoomInfo metadata.
	bundlePath := filepath.Join(tmp, "TestClassroom.bundle")
	if err := os.WriteFile(bundlePath, []byte("PK\x03\x04MOCK-BUNDLE-DATA-1234567890"), 0o644); err != nil {
		t.Fatalf("write bundle: %v", err)
	}
	bundleRoom, err := stdCore.CreatePersistentRoom(core.PersistentRoomConfig{
		Name:      "HTTP Bundle Room",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  bundlePath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(bundle): %v", err)
	}
	if bundleRoom.WorldAssetKind != core.WorldAssetKindBundle || bundleRoom.WorldAssetScene != "TestClassroom" {
		t.Fatalf("unexpected bundleRoom metadata: %+v", bundleRoom)
	}
	bHead, err := http.Head(base + bundleRoom.WorldAssetURL)
	if err != nil {
		t.Fatalf("HEAD bundle: %v", err)
	}
	_ = bHead.Body.Close()
	if bHead.StatusCode != http.StatusOK ||
		bHead.Header.Get("X-World-Asset-Kind") != core.WorldAssetKindBundle ||
		bHead.Header.Get("X-World-Scene-Name") != "TestClassroom" {
		t.Fatalf("unexpected bundle HEAD headers: status=%d hdr=%v", bHead.StatusCode, bHead.Header)
	}

	// 4. Verify companion .glb alongside USDZ is auto-discovered, served over HTTP, and decrypts cleanly.
	glbPath := filepath.Join(tmp, "TestScene.glb")
	glbPlain := append([]byte("glTF\x02\x00\x00\x00"), bytes.Repeat([]byte("GLB-HTTP-WORLD-PAYLOAD-"), 6000)...)
	if err := os.WriteFile(glbPath, glbPlain, 0o644); err != nil {
		t.Fatalf("write glb: %v", err)
	}
	glbRoom, err := stdCore.CreatePersistentRoom(core.PersistentRoomConfig{
		Name:      "HTTP Dual GLB Room",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(glb dual): %v", err)
	}
	if glbRoom.WorldGlbHash == "" || glbRoom.WorldGlbSize <= 0 {
		t.Fatalf("expected sibling GLB metadata on glbRoom, got %+v", glbRoom)
	}
	gInfoResp, err := http.Get(base + "/api/v1/worlds/" + glbRoom.WorldGlbHash + "/info")
	if err != nil {
		t.Fatalf("GET glb info: %v", err)
	}
	defer gInfoResp.Body.Close()
	var gInfo protocol.WorldAssetInfoResponse
	if err := json.NewDecoder(gInfoResp.Body).Decode(&gInfo); err != nil {
		t.Fatalf("decode glb info: %v", err)
	}
	if gInfo.AssetKind != core.WorldAssetKindGLB || gInfo.PlainHash == "" {
		t.Fatalf("unexpected glb info: %+v", gInfo)
	}
	gDlResp, err := http.Get(base + "/api/v1/worlds/" + glbRoom.WorldGlbHash)
	if err != nil {
		t.Fatalf("GET glb blob: %v", err)
	}
	defer gDlResp.Body.Close()
	var gPlainSum [32]byte
	rawGPlain, _ := hex.DecodeString(gInfo.PlainHash)
	copy(gPlainSum[:], rawGPlain)
	var gDecrypted bytes.Buffer
	if _, err := vrmcrypto.DecryptStreamConvergent(gDlResp.Body, gPlainSum, &gDecrypted); err != nil {
		t.Fatalf("decrypt HTTP glb blob: %v", err)
	}
	if !bytes.Equal(gDecrypted.Bytes(), glbPlain) {
		t.Fatalf("decrypted HTTP glb mismatch: got %d bytes, want %d", gDecrypted.Len(), len(glbPlain))
	}
}
