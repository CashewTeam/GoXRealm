package core

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

func writeTestPNG(t *testing.T, path string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 60, G: 130, B: 240, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return buf.Bytes()
}

func writeTestUSDZ(t *testing.T, path string, sizeBytes int) []byte {
	t.Helper()
	data := bytes.Repeat([]byte("PK\x03\x04MOCK-USDZ-SCENE-DATA-0123456789"), sizeBytes/35+1)[:sizeBytes]
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write usdz: %v", err)
	}
	return data
}

func TestUSDWorldStandaloneOnlyGuard(t *testing.T) {
	// DefaultConfig() (used by embedded servers) MUST disable USD worlds.
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(t.TempDir(), "avatars")
	cfg.AdminUUIDs = []string{"00000000-0000-4000-8000-000000000001"}
	srv := NewServer(cfg)

	if srv.USDWorldsEnabled() {
		t.Fatal("expected USD worlds disabled by default (embedded server guard)")
	}

	wtUSD := protocol.WorldTypeUSD
	if _, err := srv.CreateRoomWithOptions("BlockedUSD", 4, nil, &wtUSD); !errors.Is(err, ErrUSDWorldDisabled) {
		t.Fatalf("expected ErrUSDWorldDisabled from CreateRoomWithOptions, got %v", err)
	}
	if _, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "BlockedPersistentUSD",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  "fake.usdz",
	}); !errors.Is(err, ErrUSDWorldDisabled) {
		t.Fatalf("expected ErrUSDWorldDisabled from CreatePersistentRoom, got %v", err)
	}

	adminSender := &mockSender{}
	admin, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000001",
		Name:            "WorldOwner",
		ClientType:      protocol.ClientTypeDesktop,
	}, adminSender)
	if err != nil {
		t.Fatalf("register admin: %v", err)
	}
	clearTexts(adminSender)
	raw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 1, protocol.RoomWorldUpdateRequest{
		Action:         protocol.RoomWorldActionSetType,
		WorldType:      protocol.WorldTypeUSD,
		WorldAssetHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	srv.HandleTextMessage(admin.ID, raw)
	env := decodeLastEnvelope(t, adminSender)
	if env.Type != protocol.TypeError {
		t.Fatalf("expected error envelope on embedded server USD world switch, got %s", env.Type)
	}
	var errData protocol.ErrorData
	_ = json.Unmarshal(env.Data, &errData)
	if errData.Code != "USD_WORLD_DISABLED" {
		t.Fatalf("expected USD_WORLD_DISABLED code, got %+v", errData)
	}
}

func TestStandaloneUSDRoomPersistenceCoverCryptoAndRestart(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "Classroom.usdz")
	usdzPlain := writeTestUSDZ(t, usdzPath, 2*1024*1024+777) // > 2 MiB (3 chunks)
	coverPath := filepath.Join(tmp, "cover.png")
	coverBytes := writeTestPNG(t, coverPath)

	roomsPath := filepath.Join(tmp, "rooms.json")
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.RoomsConfigPath = roomsPath
	cfg.EnableUSDWorlds = true

	srv := NewServer(cfg)
	if !srv.USDWorldsEnabled() {
		t.Fatal("expected USD worlds enabled on standalone server")
	}

	wantRot := [3]float32{-90, 180, 15.5}
	created, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:             "Classroom Hall",
		MaxPlayers:       6,
		LayoutType:       protocol.RoomLayoutRound,
		RoundRadius:      1.5,
		WorldType:        protocol.WorldTypeUSD,
		USDZPath:         usdzPath,
		CoverPath:        coverPath,
		WorldRotationDeg: wantRot,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom: %v", err)
	}
	if created.RoomID == 0 || created.WorldType != protocol.WorldTypeUSD || !created.Persistent {
		t.Fatalf("unexpected created room: %+v", created)
	}
	if created.WorldRotationDeg == nil || *created.WorldRotationDeg != wantRot {
		t.Fatalf("expected WorldRotationDeg=%v, got=%v", wantRot, created.WorldRotationDeg)
	}
	if !created.WorldAssetEncrypted || created.WorldAssetHash == "" || created.WorldAssetPlainHash == "" {
		t.Fatalf("expected convergent world asset hashes, got %+v", created)
	}
	if created.WorldAssetIV != "" {
		t.Fatalf("public RoomInfo should omit roomKey-sealed worldAssetIv, got %q", created.WorldAssetIV)
	}
	if created.WorldAssetPlainSize != int64(len(usdzPlain)) || created.WorldAssetSize != vrmcrypto.ChunkedCipherSize(int64(len(usdzPlain)), vrmcrypto.DefaultChunkSize) {
		t.Fatalf("unexpected world asset sizes: plain=%d cipher=%d", created.WorldAssetPlainSize, created.WorldAssetSize)
	}
	if created.WorldAssetURL != "/api/v1/worlds/"+created.WorldAssetHash {
		t.Fatalf("unexpected worldAssetUrl: %q", created.WorldAssetURL)
	}
	if created.CoverHash == "" || created.CoverURL != "/api/v1/covers/"+created.CoverHash {
		t.Fatalf("unexpected cover metadata: hash=%q url=%q", created.CoverHash, created.CoverURL)
	}

	// Verify cover bytes stored cleanly in CoverStore
	cf, ct, csz, _, err := srv.CoverStore().Open(created.CoverHash)
	if err != nil {
		t.Fatalf("open cover: %v", err)
	}
	var gotCover bytes.Buffer
	_, _ = gotCover.ReadFrom(cf)
	_ = cf.Close()
	if ct != "image/png" || csz != int64(len(coverBytes)) || !bytes.Equal(gotCover.Bytes(), coverBytes) {
		t.Fatalf("cover mismatch: ct=%q size=%d", ct, csz)
	}

	// Register a client with ECDH into the USD room -> verify WelcomeData includes v2c: worldAssetIv
	cPriv, cPub, err := vrmcrypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	sender := &mockSender{}
	player, welcome, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "11111111-1111-4111-8111-111111111111",
		Name:            "PicoGuest",
		ClientType:      protocol.ClientTypeXR,
		RoomID:          created.RoomID,
		ClientPubKey:    cPub,
	}, sender)
	if err != nil {
		t.Fatalf("register player: %v", err)
	}
	if welcome.Room.WorldAssetIV == "" {
		t.Fatal("expected member WelcomeData.Room.WorldAssetIV to be populated")
	}
	sessKey, err := vrmcrypto.DeriveSessionKey(cPriv, welcome.ServerPubKey, "")
	if err != nil {
		t.Fatalf("derive session key: %v", err)
	}
	roomKey, err := vrmcrypto.OpenBox(sessKey, welcome.RoomKeyEnc)
	if err != nil {
		t.Fatalf("open room key: %v", err)
	}
	plainSum, plainHex, ok, err := vrmcrypto.UnsealConvergentChunkedPlainHash(roomKey, welcome.Room.WorldAssetIV)
	if err != nil || !ok || plainHex != created.WorldAssetPlainHash {
		t.Fatalf("unseal worldAssetIv failed: ok=%v hex=%s want=%s err=%v", ok, plainHex, created.WorldAssetPlainHash, err)
	}

	// Stream-decrypt encrypted blob from WorldStore and compare byte-for-byte with original USDZ!
	wf, _, _, err := srv.WorldStore().Open(created.WorldAssetHash)
	if err != nil {
		t.Fatalf("open world blob: %v", err)
	}
	var decrypted bytes.Buffer
	decLen, err := vrmcrypto.DecryptStreamConvergent(wf, plainSum, &decrypted)
	_ = wf.Close()
	if err != nil || decLen != int64(len(usdzPlain)) || !bytes.Equal(decrypted.Bytes(), usdzPlain) {
		t.Fatalf("world decrypt roundtrip mismatch: err=%v decLen=%d", err, decLen)
	}

	// Persistent room MUST NOT be reaped when last player leaves!
	srv.UnregisterPlayer(player.ID, "disconnect")
	if _, exists := srv.GetRoomInfo(created.RoomID); !exists {
		t.Fatalf("persistent room #%d was unexpectedly reaped when empty", created.RoomID)
	}

	// Simulate full server restart with a brand-new core.Server pointing to same config/cache/rooms.json
	srv2 := NewServer(cfg)
	restored, exists := srv2.GetRoomInfo(created.RoomID)
	if !exists {
		t.Fatalf("persistent room #%d was not restored after restart", created.RoomID)
	}
	if restored.Name != "Classroom Hall" || restored.WorldType != protocol.WorldTypeUSD ||
		restored.WorldAssetHash != created.WorldAssetHash || restored.CoverHash != created.CoverHash || !restored.Persistent {
		t.Fatalf("restored room mismatch: got=%+v want=%+v", restored, created)
	}
	if restored.WorldRotationDeg == nil || *restored.WorldRotationDeg != wantRot {
		t.Fatalf("restored WorldRotationDeg mismatch: got=%v want=%v", restored.WorldRotationDeg, wantRot)
	}

	// Updating rotation live back to [0,0,0] must persist and appear explicitly on RoomInfo
	resetRot := [3]float32{0, 0, 0}
	updatedInfo, err := srv2.UpdatePersistentRoom(PersistentRoomConfig{
		RoomID:           created.RoomID,
		Name:             "Classroom Hall",
		MaxPlayers:       6,
		LayoutType:       protocol.RoomLayoutRound,
		RoundRadius:      1.5,
		WorldType:        protocol.WorldTypeUSD,
		USDZPath:         usdzPath,
		CoverHash:        created.CoverHash,
		WorldRotationDeg: resetRot,
	})
	if err != nil {
		t.Fatalf("UpdatePersistentRoom reset rotation: %v", err)
	}
	if updatedInfo.WorldRotationDeg == nil || *updatedInfo.WorldRotationDeg != resetRot {
		t.Fatalf("expected updated WorldRotationDeg=%v, got=%v", resetRot, updatedInfo.WorldRotationDeg)
	}

	// Deleting Lobby #0 must fail; deleting custom room must persist across restart.
	if err := srv2.DeletePersistentRoom(protocol.LobbyRoomID); err == nil {
		t.Fatal("expected deleting Lobby #0 to fail")
	}
	if err := srv2.DeletePersistentRoom(created.RoomID); err != nil {
		t.Fatalf("DeletePersistentRoom: %v", err)
	}
	srv3 := NewServer(cfg)
	if _, stillThere := srv3.GetRoomInfo(created.RoomID); stillThere {
		t.Fatalf("deleted room #%d unexpectedly reappeared after restart", created.RoomID)
	}
}

func TestPasswordProtectedUSDWorldUsesPskIVInsteadOfPlainHash(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "Private.usdz")
	writeTestUSDZ(t, usdzPath, 64*1024)

	cfg := DefaultConfig()
	cfg.RoomPassword = "lan-secret-42"
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true

	srv := NewServer(cfg)
	info, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "Private USD",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom: %v", err)
	}
	if info.WorldAssetPlainHash != "" {
		t.Fatalf("password-protected room must NOT expose plaintext plainHash, got %q", info.WorldAssetPlainHash)
	}
	if info.WorldAssetPskIV == "" {
		t.Fatal("expected worldAssetPskIv on password-protected USD room")
	}
	_, gotPlainHex, ok, err := vrmcrypto.UnsealConvergentPskPlainHash("lan-secret-42", info.WorldAssetPskIV)
	if err != nil || !ok || len(gotPlainHex) != 64 {
		t.Fatalf("unseal worldAssetPskIv failed: ok=%v hex=%q err=%v", ok, gotPlainHex, err)
	}
	if _, _, _, err := vrmcrypto.UnsealConvergentPskPlainHash("wrong-password", info.WorldAssetPskIV); err == nil {
		t.Fatal("expected wrong password to fail unsealing worldAssetPskIv")
	}

	assetInfo, err := srv.GetWorldAssetInfo(info.WorldAssetHash)
	if err != nil {
		t.Fatalf("GetWorldAssetInfo: %v", err)
	}
	if assetInfo.PlainHash != "" || assetInfo.PskIV == "" {
		t.Fatalf("expected GetWorldAssetInfo to hide plainHash and return pskIv, got %+v", assetInfo)
	}
}

func TestRealClassroomUSDZStreamingEncryptDecrypt(t *testing.T) {
	classroomPath := filepath.Join("..", "..", "..", "assets", "USD", "Classroom.usdz")
	info, err := os.Stat(classroomPath)
	if err != nil {
		t.Skipf("real Classroom.usdz not found at %s: %v", classroomPath, err)
	}

	tmp := t.TempDir()
	ws, err := NewWorldStore(filepath.Join(tmp, "worlds"), DefaultMaxWorldBytes, nil)
	if err != nil {
		t.Fatalf("NewWorldStore: %v", err)
	}

	meta, err := ws.IndexLocalUSDZ(classroomPath)
	if err != nil {
		t.Fatalf("IndexLocalUSDZ(Classroom.usdz): %v", err)
	}
	if meta.PlainSize != info.Size() || meta.CipherSize != vrmcrypto.ChunkedCipherSize(info.Size(), vrmcrypto.DefaultChunkSize) {
		t.Fatalf("Classroom.usdz size mismatch: plain=%d(want %d) cipher=%d", meta.PlainSize, info.Size(), meta.CipherSize)
	}

	// Second call must hit mtime+size fast-path immediately.
	meta2, err := ws.IndexLocalUSDZ(classroomPath)
	if err != nil || meta2.BlobHash != meta.BlobHash {
		t.Fatalf("re-index fast-path failed: err=%v hash=%s vs %s", err, meta2.BlobHash, meta.BlobHash)
	}

	// Stream-decrypt directly to a temp file (zero 79MB RAM buffer) and verify SHA-256!
	plainSum, err := meta.PlainHashBytes()
	if err != nil {
		t.Fatalf("PlainHashBytes: %v", err)
	}
	encFile, _, _, err := ws.Open(meta.BlobHash)
	if err != nil {
		t.Fatalf("Open encrypted Classroom.usdz: %v", err)
	}
	defer encFile.Close()

	decOut, err := os.Create(filepath.Join(tmp, "Classroom_decrypted.usdz"))
	if err != nil {
		t.Fatalf("create dec out: %v", err)
	}
	defer decOut.Close()

	decSize, err := vrmcrypto.DecryptStreamConvergent(encFile, plainSum, decOut)
	if err != nil {
		t.Fatalf("DecryptStreamConvergent(Classroom.usdz): %v", err)
	}
	if decSize != info.Size() {
		t.Fatalf("decrypted size %d != original %d", decSize, info.Size())
	}
}

func writeTestBundleZip(t *testing.T, path string, entries map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create test bundle: %v", err)
	}
	zw := zip.NewWriter(f)
	for name, content := range entries {
		w, wErr := zw.Create(name)
		if wErr != nil {
			_ = zw.Close()
			_ = f.Close()
			t.Fatalf("create zip entry %s: %v", name, wErr)
		}
		if _, wErr := w.Write(content); wErr != nil {
			_ = zw.Close()
			_ = f.Close()
			t.Fatalf("write zip entry %s: %v", name, wErr)
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		t.Fatalf("close zip writer: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close test bundle: %v", err)
	}
}

func TestParseAssetInfoScenesAndIsSpatialBundleFile(t *testing.T) {
	// Protobuf byte fixture matching real spatialbundle AssetInfo.json records:
	// field 1 = "scene" (\x0a\x05scene), field 2 = varint id (\x10...), field 3 = name (\x1a...), field 4 = path (\x22...)
	fixture := []byte("ProtoBuf\n\x9f\x86\x80\x80\x00")
	fixture = append(fixture, []byte{0x0a, 0x05, 's', 'c', 'e', 'n', 'e', 0x10, 0x1e, 0x1a, 0x16}...)
	fixture = append(fixture, []byte("MaterialTemplatesScene")...)
	fixture = append(fixture, []byte{0x22, 0x17}...)
	fixture = append(fixture, []byte("/MaterialTemplatesScene")...)
	fixture = append(fixture, []byte("*&MaterialTemplatesScene/Root/Cel_Opaque")...)
	fixture = append(fixture, []byte{0x0a, 0x05, 's', 'c', 'e', 'n', 'e', 0x10, 0x24, 0x1a, 0x09}...)
	fixture = append(fixture, []byte("Classroom")...)
	fixture = append(fixture, []byte{0x22, 0x0a}...)
	fixture = append(fixture, []byte("/Classroom")...)

	scenes := parseAssetInfoScenes(fixture)
	if len(scenes) != 2 || scenes[0] != "MaterialTemplatesScene" || scenes[1] != "Classroom" {
		t.Fatalf("unexpected parsed bundle scenes: %#v", scenes)
	}

	tmp := t.TempDir()
	bundleByExt := filepath.Join(tmp, "RoomScene.bundle")
	writeTestBundleZip(t, bundleByExt, map[string][]byte{
		"BundleInfo.json": []byte(`{"archiveType":"Zip"}`),
		"1.scene.data":    []byte("scene-binary"),
	})
	if !IsSpatialBundleFile(bundleByExt) {
		t.Fatal("expected .bundle ZIP to be detected as SpatialBundle")
	}

	// Also detect bundle by central directory entries even if renamed to .dat
	bundleByCD := filepath.Join(tmp, "RenamedArchive.dat")
	writeTestBundleZip(t, bundleByCD, map[string][]byte{
		"AssetInfo.json": []byte("dummy"),
		"30.scene.data":  []byte("scene"),
	})
	if !IsSpatialBundleFile(bundleByCD) {
		t.Fatal("expected archive with AssetInfo.json / *.scene.data to be detected as SpatialBundle")
	}

	// Plain USDZ should NOT be detected as a bundle
	plainUSDZ := filepath.Join(tmp, "Office.usdz")
	writeTestBundleZip(t, plainUSDZ, map[string][]byte{
		"Office.usdc":    []byte("PXR-USDC"),
		"textures/a.png": []byte("png"),
	})
	if IsSpatialBundleFile(plainUSDZ) {
		t.Fatal("plain USDZ must not be detected as SpatialBundle")
	}
}

func TestWorldStoreAndPersistentRoomIndexBundleAsset(t *testing.T) {
	tmp := t.TempDir()
	bundlePath := filepath.Join(tmp, "Classroom.bundle")
	bundleBytes := bytes.Repeat([]byte("PK-TEST-BUNDLE"), 4096)
	// Write valid zip central directory wrapping BundleInfo.json + 1.scene.data
	writeTestBundleZip(t, bundlePath, map[string][]byte{
		"BundleInfo.json": []byte(`{"archiveType":"Zip"}`),
		"1.scene.data":    bundleBytes,
	})

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true

	srv := NewServer(cfg)
	created, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "Classroom Bundle",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  bundlePath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(bundle): %v", err)
	}
	if created.WorldAssetKind != WorldAssetKindBundle || created.WorldAssetScene != "Classroom" || created.WorldAssetName != "Classroom.bundle" {
		t.Fatalf("unexpected bundle RoomInfo: kind=%q scene=%q name=%q", created.WorldAssetKind, created.WorldAssetScene, created.WorldAssetName)
	}

	assetInfo, err := srv.GetWorldAssetInfo(created.WorldAssetHash)
	if err != nil {
		t.Fatalf("GetWorldAssetInfo: %v", err)
	}
	if assetInfo.AssetKind != WorldAssetKindBundle || assetInfo.SceneName != "Classroom" {
		t.Fatalf("unexpected WorldAssetInfoResponse for bundle: %+v", assetInfo)
	}
}

func TestRealClassroomCompiledBundleInspection(t *testing.T) {
	bundlePath := filepath.Join("..", "..", "..", "assets", "USD", "Classroom.bundle")
	if _, err := os.Stat(bundlePath); err != nil {
		t.Skipf("real Classroom.bundle not found at %s: %v", bundlePath, err)
	}
	if !IsSpatialBundleFile(bundlePath) {
		t.Fatalf("expected %s to be recognized as SpatialBundle", bundlePath)
	}
	scenes, err := InspectBundleScenes(bundlePath)
	if err != nil {
		t.Fatalf("InspectBundleScenes(Classroom.bundle): %v", err)
	}
	if len(scenes) == 0 || scenes[0] != "Classroom" {
		t.Fatalf("expected scene [Classroom], got %#v", scenes)
	}
}

func TestInspectBundleScenesPureGoZstd(t *testing.T) {
	// Build a protobuf AssetInfo.json fixture compressed using ZIP method 93 (Zstd),
	// matching real PICO Spatial Editor .bundle archives, and verify InspectBundleScenes
	// decodes it purely in Go without needing external tar/bsdtar.
	fixture := []byte("ProtoBuf\n\x9f\x86\x80\x80\x00")
	fixture = append(fixture, []byte{0x0a, 0x05, 's', 'c', 'e', 'n', 'e', 0x10, 0x24, 0x1a, 0x0c}...)
	fixture = append(fixture, []byte("SpringCampus")...)
	fixture = append(fixture, []byte{0x22, 0x0d}...)
	fixture = append(fixture, []byte("/SpringCampus")...)

	tmp := t.TempDir()
	bundlePath := filepath.Join(tmp, "RenamedFile.bundle")
	f, err := os.Create(bundlePath)
	if err != nil {
		t.Fatalf("create zstd bundle: %v", err)
	}
	zw := zip.NewWriter(f)
	zw.RegisterCompressor(zipMethodZstd, func(w io.Writer) (io.WriteCloser, error) {
		return zstd.NewWriter(w)
	})
	hdr := &zip.FileHeader{
		Name:   "AssetInfo.json",
		Method: zipMethodZstd,
	}
	ew, err := zw.CreateHeader(hdr)
	if err != nil {
		_ = zw.Close()
		_ = f.Close()
		t.Fatalf("create zstd entry: %v", err)
	}
	if _, err := ew.Write(fixture); err != nil {
		_ = zw.Close()
		_ = f.Close()
		t.Fatalf("write zstd entry: %v", err)
	}
	if bw, err := zw.Create("BundleInfo.json"); err == nil {
		_, _ = bw.Write([]byte(`{"archiveType":"Zip"}`))
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		t.Fatalf("close zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}

	scenes, err := InspectBundleScenes(bundlePath)
	if err != nil {
		t.Fatalf("InspectBundleScenes(zstd bundle): %v", err)
	}
	if len(scenes) != 1 || scenes[0] != "SpringCampus" {
		t.Fatalf("expected [SpringCampus] from pure-Go Zstd bundle, got %#v", scenes)
	}
}

func TestConfigResolveRelativePaths(t *testing.T) {
	base := t.TempDir()
	cfgPath := filepath.Join(base, "etc", "goxrealm", "config.json")
	cfgDir := filepath.Dir(cfgPath)

	cfg := DefaultConfig()
	cfg.RoomsConfigPath = "rooms.json"
	cfg.TLSCertFile = "certs/server.crt"
	cfg.TLSKeyFile = "certs/server.key"
	cfg.ResolveRelativePaths(cfgPath)

	wantAvatars := filepath.Join(cfgDir, "cache", "avatars")
	wantWorlds := filepath.Join(cfgDir, "cache", "worlds")
	wantCovers := filepath.Join(cfgDir, "cache", "covers")
	wantRooms := filepath.Join(cfgDir, "rooms.json")
	wantCert := filepath.Join(cfgDir, "certs", "server.crt")
	wantKey := filepath.Join(cfgDir, "certs", "server.key")

	if cfg.AvatarCacheDir != wantAvatars {
		t.Errorf("AvatarCacheDir = %q, want %q", cfg.AvatarCacheDir, wantAvatars)
	}
	if cfg.WorldCacheDir != wantWorlds {
		t.Errorf("WorldCacheDir = %q, want %q", cfg.WorldCacheDir, wantWorlds)
	}
	if cfg.CoverCacheDir != wantCovers {
		t.Errorf("CoverCacheDir = %q, want %q", cfg.CoverCacheDir, wantCovers)
	}
	if cfg.RoomsConfigPath != wantRooms {
		t.Errorf("RoomsConfigPath = %q, want %q", cfg.RoomsConfigPath, wantRooms)
	}
	if cfg.TLSCertFile != wantCert || cfg.TLSKeyFile != wantKey {
		t.Errorf("TLS paths = (%q, %q), want (%q, %q)", cfg.TLSCertFile, cfg.TLSKeyFile, wantCert, wantKey)
	}

	// Default config.json in cwd keeps relative paths unchanged.
	cwdCfg := DefaultConfig()
	cwdCfg.ResolveRelativePaths("config.json")
	if cwdCfg.RoomsConfigPath != "rooms.json" {
		t.Errorf("cwd RoomsConfigPath = %q, want rooms.json", cwdCfg.RoomsConfigPath)
	}
	if filepath.IsAbs(cwdCfg.AvatarCacheDir) {
		t.Errorf("cwd AvatarCacheDir should stay relative, got %q", cwdCfg.AvatarCacheDir)
	}
}

func TestCompanionGLBAutoDiscoveryAndPersistenceReload(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "Gallery.usdz")
	glbPath := filepath.Join(tmp, "Gallery.glb")
	explicitGlbPath := filepath.Join(tmp, "CustomGallery.glb")

	usdzPayload := bytes.Repeat([]byte("PK\x03\x04GALLERY-USDZ-"), 128)
	glbPayload := append([]byte("glTF\x02\x00\x00\x00"), bytes.Repeat([]byte("BIN-GLB-AUTO-"), 256)...)
	customGlbPayload := append([]byte("glTF\x02\x00\x00\x00"), bytes.Repeat([]byte("BIN-GLB-CUSTOM-"), 256)...)

	if err := os.WriteFile(usdzPath, usdzPayload, 0o644); err != nil {
		t.Fatalf("write usdz: %v", err)
	}
	if err := os.WriteFile(glbPath, glbPayload, 0o644); err != nil {
		t.Fatalf("write sibling glb: %v", err)
	}
	if err := os.WriteFile(explicitGlbPath, customGlbPayload, 0o644); err != nil {
		t.Fatalf("write explicit glb: %v", err)
	}

	if got := FindExistingCompanionGLB(usdzPath); got != filepath.Clean(glbPath) {
		t.Fatalf("FindExistingCompanionGLB = %q, want %q", got, glbPath)
	}

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true
	cfg.RoomPassword = "secret-room-password"

	srv := NewServer(cfg)
	created, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "Auto GLB Room",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom: %v", err)
	}
	if created.WorldGlbHash == "" || created.WorldGlbSize <= 0 {
		t.Fatalf("expected auto-discovered companion GLB on RoomInfo, got %+v", created)
	}
	glbInfo, err := srv.GetWorldAssetInfo(created.WorldGlbHash)
	if err != nil {
		t.Fatalf("GetWorldAssetInfo(glb): %v", err)
	}
	if glbInfo.AssetKind != WorldAssetKindGLB || glbInfo.PskIV == "" {
		t.Fatalf("unexpected GLB WorldAssetInfo: %+v", glbInfo)
	}

	// Update to explicit GLBPath and verify persistence reload preserves both hashes
	updated, err := srv.UpdatePersistentRoom(PersistentRoomConfig{
		RoomID:    created.RoomID,
		Name:      "Explicit GLB Room",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
		GLBPath:   explicitGlbPath,
	})
	if err != nil {
		t.Fatalf("UpdatePersistentRoom: %v", err)
	}
	if updated.WorldGlbHash == "" || updated.WorldGlbHash == created.WorldGlbHash {
		t.Fatalf("expected updated WorldGlbHash for explicit GLB, got %q vs old %q", updated.WorldGlbHash, created.WorldGlbHash)
	}

	srvReloaded := NewServer(cfg)
	found, ok := srvReloaded.GetRoomInfo(created.RoomID)
	if !ok || found.WorldGlbHash != updated.WorldGlbHash || found.WorldAssetHash != updated.WorldAssetHash {
		t.Fatalf("reloaded server room mismatch (ok=%v): %+v (want glb=%s asset=%s)", ok, found, updated.WorldGlbHash, updated.WorldAssetHash)
	}
}

func TestStandaloneGLBPrimaryWorldRoom(t *testing.T) {
	tmp := t.TempDir()
	glbPath := filepath.Join(tmp, "Cafe.glb")
	glbPayload := append([]byte("glTF\x02\x00\x00\x00"), bytes.Repeat([]byte("BIN-GLB-PRIMARY-"), 256)...)
	if err := os.WriteFile(glbPath, glbPayload, 0o644); err != nil {
		t.Fatalf("write glb: %v", err)
	}

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true

	srv := NewServer(cfg)
	created, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "Cafe GLB Only",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  glbPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(glb primary): %v", err)
	}
	if created.WorldAssetKind != WorldAssetKindGLB || created.WorldAssetName != "Cafe.glb" {
		t.Fatalf("unexpected primary GLB room info: %+v", created)
	}
	if created.WorldAssetHash == "" || created.WorldGlbHash != created.WorldAssetHash {
		t.Fatalf("expected primary GLB to populate matching WorldAssetHash & WorldGlbHash, got asset=%q glb=%q", created.WorldAssetHash, created.WorldGlbHash)
	}
}

func TestUSDWorldLockedAgainstPlayerUpdates(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "LockedHall.usdz")
	writeTestUSDZ(t, usdzPath, 64*1024)

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true
	cfg.AdminUUIDs = []string{"00000000-0000-4000-8000-0000000000aa"}

	srv := NewServer(cfg)

	// Clients must not be able to create USD rooms via CreateRoomWithOptions even on standalone server.
	wtUSD := protocol.WorldTypeUSD
	if _, err := srv.CreateRoomWithOptions("ClientUSD", 4, nil, &wtUSD); !errors.Is(err, ErrUSDWorldLocked) {
		t.Fatalf("expected ErrUSDWorldLocked from CreateRoomWithOptions, got %v", err)
	}

	usdRoom, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "Locked USD Hall",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom: %v", err)
	}

	xrAdminSender := &mockSender{}
	xrAdmin, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-0000000000aa",
		Name:            "XRAdmin",
		ClientType:      protocol.ClientTypeXR,
		RoomID:          usdRoom.RoomID,
	}, xrAdminSender)
	if err != nil {
		t.Fatalf("register xr admin: %v", err)
	}

	expectLocked := func(name string, req protocol.RoomWorldUpdateRequest) {
		t.Helper()
		clearTexts(xrAdminSender)
		raw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 1, req)
		srv.HandleTextMessage(xrAdmin.ID, raw)
		env := decodeLastEnvelope(t, xrAdminSender)
		if env.Type != protocol.TypeError {
			t.Fatalf("%s: expected error envelope, got %s", name, env.Type)
		}
		var errData protocol.ErrorData
		_ = json.Unmarshal(env.Data, &errData)
		if errData.Code != "WORLD_TYPE_LOCKED" {
			t.Fatalf("%s: expected WORLD_TYPE_LOCKED, got %+v", name, errData)
		}
	}

	// 1. Inside a USD room, every room_world_update action must be rejected and preserve USD state.
	expectLocked("usd->default", protocol.RoomWorldUpdateRequest{
		Action:    protocol.RoomWorldActionSetType,
		WorldType: protocol.WorldTypeDefault,
	})
	expectLocked("usd->xr", protocol.RoomWorldUpdateRequest{
		Action:    protocol.RoomWorldActionSetType,
		WorldType: protocol.WorldTypeXR,
	})
	expectLocked("usd->usd", protocol.RoomWorldUpdateRequest{
		Action:         protocol.RoomWorldActionSetType,
		WorldType:      protocol.WorldTypeUSD,
		WorldAssetHash: usdRoom.WorldAssetHash,
	})
	expectLocked("usd takeover", protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	expectLocked("usd release", protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionRelease,
	})
	expectLocked("usd reset_origin", protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionResetOrigin,
	})

	info, ok := srv.GetRoomInfo(usdRoom.RoomID)
	if !ok || info.WorldType != protocol.WorldTypeUSD || info.WorldAssetHash != usdRoom.WorldAssetHash {
		t.Fatalf("USD room state was mutated despite lock: ok=%v info=%+v", ok, info)
	}

	// 2. Inside a Default room (lobby), switching to USD must be rejected even with a valid cached hash.
	joinLobbyRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomJoin, 2, protocol.RoomJoinRequest{RoomID: protocol.LobbyRoomID})
	srv.HandleTextMessage(xrAdmin.ID, joinLobbyRaw)

	expectLocked("default->usd", protocol.RoomWorldUpdateRequest{
		Action:         protocol.RoomWorldActionSetType,
		WorldType:      protocol.WorldTypeUSD,
		WorldAssetHash: usdRoom.WorldAssetHash,
	})
	lobbyInfo, _ := srv.GetRoomInfo(protocol.LobbyRoomID)
	if lobbyInfo.WorldType != protocol.WorldTypeDefault {
		t.Fatalf("expected lobby to remain Default, got %v", lobbyInfo.WorldType)
	}

	// 3. Inside an XR room, switching to USD must also be rejected, while switching back to Default still works.
	clearTexts(xrAdminSender)
	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 3, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(xrAdmin.ID, takeoverRaw)
	if env := decodeLastEnvelope(t, xrAdminSender); env.Type != protocol.TypeRoomWorldUpdated {
		t.Fatalf("expected XR takeover on lobby to succeed, got %s", env.Type)
	}

	expectLocked("xr->usd", protocol.RoomWorldUpdateRequest{
		Action:         protocol.RoomWorldActionSetType,
		WorldType:      protocol.WorldTypeUSD,
		WorldAssetHash: usdRoom.WorldAssetHash,
	})
	lobbyInfo, _ = srv.GetRoomInfo(protocol.LobbyRoomID)
	if lobbyInfo.WorldType != protocol.WorldTypeXR {
		t.Fatalf("expected lobby to remain XR, got %v", lobbyInfo.WorldType)
	}
}
