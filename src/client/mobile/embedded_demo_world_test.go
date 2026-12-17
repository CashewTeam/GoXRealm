package mobile_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"vrmlanserver/src/client/mobile"
	"vrmlanserver/src/shared/protocol"
)

func TestMobileEmbeddedServerRegisterDemoWorldRoom(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "Demo.usdz")
	glbPath := filepath.Join(tmp, "Demo.glb")
	coverPath := filepath.Join(tmp, "Demo.cover.jpg")
	if err := os.WriteFile(usdzPath, []byte("PK\x03\x04dummy-usdz-content"), 0o600); err != nil {
		t.Fatalf("write dummy usdz: %v", err)
	}
	if err := os.WriteFile(glbPath, []byte("glTF\x02\x00\x00\x00dummy-glb"), 0o600); err != nil {
		t.Fatalf("write dummy glb: %v", err)
	}
	// Minimal JPEG SOI+EOI bytes
	if err := os.WriteFile(coverPath, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}, 0o600); err != nil {
		t.Fatalf("write dummy cover: %v", err)
	}

	emb := mobile.NewEmbeddedServer()
	if err := emb.StartWithHost(
		"DemoHost",
		"127.0.0.1:0",
		filepath.Join(tmp, "cache"),
		"",
		"11111111-1111-4111-8111-111111111111",
		6,
		int(protocol.RoomLayoutRound),
		int(protocol.WorldTypeUSD), // should clamp Public Lobby to Default
	); err != nil {
		t.Fatalf("StartWithHost: %v", err)
	}
	defer func() { _ = emb.Stop() }()

	if err := emb.RegisterDemoWorldRoom("春季教室 (演示)", usdzPath, glbPath, coverPath, 6, 0); err != nil {
		t.Fatalf("RegisterDemoWorldRoom: %v", err)
	}
	// Calling again with the same name must be idempotent.
	if err := emb.RegisterDemoWorldRoom("春季教室 (演示)", usdzPath, glbPath, coverPath, 6, 0); err != nil {
		t.Fatalf("RegisterDemoWorldRoom second call: %v", err)
	}

	rawStatus, err := emb.GetStatusJSON()
	if err != nil {
		t.Fatalf("GetStatusJSON: %v", err)
	}
	var st struct {
		BoundAddr string `json:"boundAddr"`
		Rooms     []struct {
			RoomID         uint32 `json:"roomId"`
			Name           string `json:"name"`
			WorldType      uint8  `json:"worldType"`
			WorldAssetHash string `json:"worldAssetHash"`
			WorldGlbHash   string `json:"worldGlbHash"`
			CoverHash      string `json:"coverHash"`
			IsBuiltInDemo  bool   `json:"isBuiltInDemo"`
		} `json:"rooms"`
	}
	if err := json.Unmarshal([]byte(rawStatus), &st); err != nil {
		t.Fatalf("unmarshal status json: %v", err)
	}

	demoCount := 0
	var demoRoomID uint32
	var worldAssetHash, worldGlbHash string
	for _, r := range st.Rooms {
		if r.Name == "Lobby" && r.WorldType != uint8(protocol.WorldTypeDefault) {
			t.Fatalf("expected Lobby worldType=%d, got %d", protocol.WorldTypeDefault, r.WorldType)
		}
		if r.Name == "春季教室 (演示)" {
			demoCount++
			demoRoomID = r.RoomID
			if !r.IsBuiltInDemo {
				t.Fatalf("expected demo room isBuiltInDemo=true, got %+v", r)
			}
			if r.WorldType != uint8(protocol.WorldTypeUSD) {
				t.Fatalf("expected demo room worldType=2, got %d", r.WorldType)
			}
			if r.WorldAssetHash == "" || r.WorldGlbHash == "" || r.CoverHash == "" {
				t.Fatalf("expected non-empty world/glb/cover hashes, got %+v", r)
			}
			worldAssetHash = r.WorldAssetHash
			worldGlbHash = r.WorldGlbHash
		}
	}
	if demoCount != 1 {
		t.Fatalf("expected exactly 1 demo room, got %d (rooms=%+v)", demoCount, st.Rooms)
	}

	// Deleting the built-in demo room MUST be rejected with "内置演示世界房间不可删除"!
	if err := emb.DeleteLocalRoom(int(demoRoomID)); err == nil || err.Error() != "内置演示世界房间不可删除" {
		t.Fatalf("expected DeleteLocalRoom on built-in demo room #%d to fail with 内置演示世界房间不可删除, got %v", demoRoomID, err)
	}

	// Legacy upgrade check: an existing persisted USD room without isBuiltInDemo gets upgraded & protected on RegisterDemoWorldRoom!
	legacyRaw, err := emb.CreateLocalRoomJSON(`{
		"name": "旧版春季教室 (演示)",
		"maxPlayers": 6,
		"layoutType": 0,
		"worldType": 2,
		"persistent": true,
		"usdzPath": ` + mustJSONQuote(usdzPath) + `
	}`)
	if err != nil {
		t.Fatalf("CreateLocalRoomJSON legacy demo: %v", err)
	}
	var legacyInfo protocol.RoomInfo
	if err := json.Unmarshal([]byte(legacyRaw), &legacyInfo); err != nil {
		t.Fatalf("unmarshal legacyInfo: %v", err)
	}
	if legacyInfo.IsBuiltInDemo {
		t.Fatalf("expected user-created room initially isBuiltInDemo=false, got %+v", legacyInfo)
	}
	if err := emb.RegisterDemoWorldRoom("旧版春季教室 (演示)", usdzPath, glbPath, coverPath, 6, 0); err != nil {
		t.Fatalf("RegisterDemoWorldRoom upgrade legacy: %v", err)
	}
	upgradedSnapRaw, err := emb.GetLocalRoomJSON(int(legacyInfo.RoomID))
	if err != nil {
		t.Fatalf("GetLocalRoomJSON upgraded legacy: %v", err)
	}
	var upgradedSnap struct {
		IsBuiltInDemo bool `json:"isBuiltInDemo"`
	}
	if err := json.Unmarshal([]byte(upgradedSnapRaw), &upgradedSnap); err != nil || !upgradedSnap.IsBuiltInDemo {
		t.Fatalf("expected upgraded legacy room isBuiltInDemo=true, err=%v raw=%s", err, upgradedSnapRaw)
	}
	if err := emb.DeleteLocalRoom(int(legacyInfo.RoomID)); err == nil || err.Error() != "内置演示世界房间不可删除" {
		t.Fatalf("expected upgraded legacy demo room protected from deletion, got %v", err)
	}

	for _, h := range []string{worldAssetHash, worldGlbHash} {
		resp, err := http.Get("http://" + st.BoundAddr + "/api/v1/worlds/" + h)
		if err != nil {
			t.Fatalf("GET world %s: %v", h, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected HTTP 200 for /api/v1/worlds/%s, got %d", h, resp.StatusCode)
		}
	}
}

func TestMobileEmbeddedServerCreateLocalRoomJSON(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "CustomWorld.usdz")
	glbOnlyPath := filepath.Join(tmp, "DesktopOnly.glb")
	coverPath := filepath.Join(tmp, "Custom.cover.jpg")
	if err := os.WriteFile(usdzPath, []byte("PK\x03\x04custom-usdz"), 0o600); err != nil {
		t.Fatalf("write usdz: %v", err)
	}
	if err := os.WriteFile(glbOnlyPath, []byte("glTF\x02\x00\x00\x00desktop-only-glb"), 0o600); err != nil {
		t.Fatalf("write glb: %v", err)
	}
	if err := os.WriteFile(coverPath, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}, 0o600); err != nil {
		t.Fatalf("write cover: %v", err)
	}

	emb := mobile.NewEmbeddedServer()
	if err := emb.StartWithHost(
		"LocalCreateHost",
		"127.0.0.1:0",
		filepath.Join(tmp, "cache"),
		"",
		"22222222-2222-4222-8222-222222222222",
		12,
		int(protocol.RoomLayoutRound),
		int(protocol.WorldTypeDefault),
	); err != nil {
		t.Fatalf("StartWithHost: %v", err)
	}
	defer func() { _ = emb.Stop() }()

	// 1. USDZ room with custom rotation & cover
	raw1, err := emb.CreateLocalRoomJSON(`{
		"name": "自制展厅",
		"maxPlayers": 10,
		"layoutType": 1,
		"roundRadius": 1.6,
		"worldType": 2,
		"persistent": true,
		"usdzPath": ` + mustJSONQuote(usdzPath) + `,
		"coverPath": ` + mustJSONQuote(coverPath) + `,
		"worldRotationDeg": [-90, 180, 0]
	}`)
	if err != nil {
		t.Fatalf("CreateLocalRoomJSON USDZ: %v", err)
	}
	var info1 protocol.RoomInfo
	if err := json.Unmarshal([]byte(raw1), &info1); err != nil {
		t.Fatalf("unmarshal info1: %v", err)
	}
	if info1.RoomID == 0 || info1.WorldType != protocol.WorldTypeUSD || info1.WorldAssetHash == "" || info1.CoverHash == "" {
		t.Fatalf("unexpected USDZ room info: %+v", info1)
	}
	if info1.WorldRotationDeg == nil || info1.WorldRotationDeg[0] != -90 || info1.WorldRotationDeg[1] != 180 {
		t.Fatalf("unexpected worldRotationDeg: %+v", info1.WorldRotationDeg)
	}

	// 2. GLB-only USD room (Godot desktop local creation without .usdz)
	raw2, err := emb.CreateLocalRoomJSON(`{
		"name": "GLB测试房",
		"maxPlayers": 6,
		"layoutType": 0,
		"worldType": 2,
		"glbPath": ` + mustJSONQuote(glbOnlyPath) + `
	}`)
	if err != nil {
		t.Fatalf("CreateLocalRoomJSON GLB-only: %v", err)
	}
	var info2 protocol.RoomInfo
	if err := json.Unmarshal([]byte(raw2), &info2); err != nil {
		t.Fatalf("unmarshal info2: %v", err)
	}
	if info2.WorldType != protocol.WorldTypeUSD || info2.WorldAssetKind != "glb" || info2.WorldGlbHash == "" || info2.WorldAssetHash != info2.WorldGlbHash {
		t.Fatalf("expected GLB-only USD room (kind=glb, matching worldAssetHash & worldGlbHash), got %+v", info2)
	}
}

func TestMobileEmbeddedServerGetUpdateDeleteLocalRoom(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "EditableWorld.usdz")
	glbPath := filepath.Join(tmp, "EditableWorld.glb")
	coverPath := filepath.Join(tmp, "Editable.cover.jpg")
	if err := os.WriteFile(usdzPath, []byte("PK\x03\x04editable-usdz"), 0o600); err != nil {
		t.Fatalf("write usdz: %v", err)
	}
	if err := os.WriteFile(glbPath, []byte("glTF\x02\x00\x00\x00editable-glb"), 0o600); err != nil {
		t.Fatalf("write glb: %v", err)
	}
	if err := os.WriteFile(coverPath, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}, 0o600); err != nil {
		t.Fatalf("write cover: %v", err)
	}

	emb := mobile.NewEmbeddedServer()
	if err := emb.StartWithHost(
		"LocalEditHost",
		"127.0.0.1:0",
		filepath.Join(tmp, "cache"),
		"",
		"33333333-3333-4333-8333-333333333333",
		12,
		int(protocol.RoomLayoutRound),
		int(protocol.WorldTypeDefault),
	); err != nil {
		t.Fatalf("StartWithHost: %v", err)
	}
	defer func() { _ = emb.Stop() }()

	createdRaw, err := emb.CreateLocalRoomJSON(`{
		"name": "初始房间",
		"maxPlayers": 8,
		"layoutType": 0,
		"roundRadius": 1.2,
		"worldType": 2,
		"persistent": true,
		"usdzPath": ` + mustJSONQuote(usdzPath) + `,
		"glbPath": ` + mustJSONQuote(glbPath) + `,
		"coverPath": ` + mustJSONQuote(coverPath) + `,
		"worldRotationDeg": [0, 90, 0]
	}`)
	if err != nil {
		t.Fatalf("CreateLocalRoomJSON: %v", err)
	}
	var created protocol.RoomInfo
	if err := json.Unmarshal([]byte(createdRaw), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	// 1. GetLocalRoomJSON returns full snapshot with paths & hashes
	snapRaw, err := emb.GetLocalRoomJSON(int(created.RoomID))
	if err != nil {
		t.Fatalf("GetLocalRoomJSON: %v", err)
	}
	var snap struct {
		RoomID           uint32     `json:"roomId"`
		Name             string     `json:"name"`
		USDZPath         string     `json:"usdzPath"`
		WorldAssetHash   string     `json:"worldAssetHash"`
		GLBPath          string     `json:"glbPath"`
		WorldGlbHash     string     `json:"worldGlbHash"`
		CoverPath        string     `json:"coverPath"`
		CoverHash        string     `json:"coverHash"`
		WorldRotationDeg [3]float32 `json:"worldRotationDeg"`
	}
	if err := json.Unmarshal([]byte(snapRaw), &snap); err != nil {
		t.Fatalf("unmarshal snap: %v", err)
	}
	if snap.USDZPath != usdzPath || snap.GLBPath != glbPath || snap.CoverPath != coverPath {
		t.Fatalf("unexpected snapshot paths: %+v", snap)
	}

	// 2. UpdateLocalRoomJSON MUST strictly reject editing USD rooms (ErrUSDWorldLocked)!
	if _, err := emb.UpdateLocalRoomJSON(int(created.RoomID), `{
		"name": "修改后展厅",
		"maxPlayers": 10,
		"layoutType": 1,
		"roundRadius": 1.8,
		"worldType": 0
	}`); err == nil {
		t.Fatalf("expected UpdateLocalRoomJSON on USD room #%d to be rejected with ErrUSDWorldLocked", created.RoomID)
	}

	// 3. Non-USD custom room CAN be edited via UpdateLocalRoomJSON (including cover set/preserve/replace/clear + CoverStore GC),
	//    but CANNOT be switched to worldType=2 (USD)
	cover2Path := filepath.Join(tmp, "EditableV2.cover.jpg")
	if err := os.WriteFile(cover2Path, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x02, 0xFF, 0xD9}, 0o600); err != nil {
		t.Fatalf("write cover2: %v", err)
	}
	nonUSDRaw, err := emb.CreateLocalRoomJSON(`{
		"name": "普通咖啡馆",
		"maxPlayers": 6,
		"layoutType": 0,
		"roundRadius": 1.2,
		"worldType": 0
	}`)
	if err != nil {
		t.Fatalf("CreateLocalRoomJSON non-USD: %v", err)
	}
	var nonUSDCreated protocol.RoomInfo
	if err := json.Unmarshal([]byte(nonUSDRaw), &nonUSDCreated); err != nil {
		t.Fatalf("unmarshal nonUSDCreated: %v", err)
	}
	if _, err := emb.UpdateLocalRoomJSON(int(nonUSDCreated.RoomID), `{"name":"非法切USD","worldType":2}`); err == nil {
		t.Fatalf("expected switching non-USD room to worldType=2 via UpdateLocalRoomJSON to fail")
	}
	updatedRaw, err := emb.UpdateLocalRoomJSON(int(nonUSDCreated.RoomID), `{
		"name": "修改后咖啡馆",
		"maxPlayers": 10,
		"layoutType": 1,
		"roundRadius": 1.8,
		"worldType": 1,
		"coverPath": ` + mustJSONQuote(cover2Path) + `
	}`)
	if err != nil {
		t.Fatalf("UpdateLocalRoomJSON non-USD: %v", err)
	}
	var updated protocol.RoomInfo
	if err := json.Unmarshal([]byte(updatedRaw), &updated); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if updated.Name != "修改后咖啡馆" || updated.MaxPlayers != 10 || updated.LayoutType != protocol.RoomLayoutType(1) || updated.WorldType != protocol.WorldTypeXR || updated.CoverHash == "" {
		t.Fatalf("unexpected updated non-USD room metadata: %+v", updated)
	}
	cover2Hash := updated.CoverHash
	cover2Cached := filepath.Join(tmp, "cache", "covers", cover2Hash+".jpg")
	if _, err := os.Stat(cover2Cached); err != nil {
		t.Fatalf("expected cover2 cached file at %s: %v", cover2Cached, err)
	}

	// Omitting coverPath & coverHash preserves existing cover2Hash
	keepRaw, err := emb.UpdateLocalRoomJSON(int(nonUSDCreated.RoomID), `{"name":"保留封面咖啡馆","worldType":1}`)
	if err != nil {
		t.Fatalf("UpdateLocalRoomJSON preserve cover: %v", err)
	}
	var kept protocol.RoomInfo
	_ = json.Unmarshal([]byte(keepRaw), &kept)
	if kept.CoverHash != cover2Hash {
		t.Fatalf("expected omitted cover fields to preserve coverHash %s, got %q", cover2Hash, kept.CoverHash)
	}

	// Explicit coverPath:"" & coverHash:"" clears cover and GCs cover2Cached from disk!
	clearedRaw, err := emb.UpdateLocalRoomJSON(int(nonUSDCreated.RoomID), `{"name":"清除封面咖啡馆","worldType":1,"coverPath":"","coverHash":""}`)
	if err != nil {
		t.Fatalf("UpdateLocalRoomJSON clear cover: %v", err)
	}
	var cleared protocol.RoomInfo
	_ = json.Unmarshal([]byte(clearedRaw), &cleared)
	if cleared.CoverHash != "" || cleared.CoverURL != "" {
		t.Fatalf("expected cover cleared, got %+v", cleared)
	}
	if _, err := os.Stat(cover2Cached); !os.IsNotExist(err) {
		t.Fatalf("expected cleared cover2 cached file pruned from disk, stat err=%v", err)
	}

	// 4. Lobby (#0) can be edited (non-USD), but cannot be deleted
	if _, err := emb.UpdateLocalRoomJSON(0, `{"name":"本地主大厅","maxPlayers":12,"layoutType":1,"worldType":0}`); err != nil {
		t.Fatalf("UpdateLocalRoomJSON Lobby #0: %v", err)
	}
	if err := emb.DeleteLocalRoom(0); err == nil {
		t.Fatalf("expected DeleteLocalRoom(0) to fail")
	}

	// 5. Custom rooms (#1+) can be deleted
	if err := emb.DeleteLocalRoom(int(nonUSDCreated.RoomID)); err != nil {
		t.Fatalf("DeleteLocalRoom(%d): %v", nonUSDCreated.RoomID, err)
	}
	if err := emb.DeleteLocalRoom(int(created.RoomID)); err != nil {
		t.Fatalf("DeleteLocalRoom(%d): %v", created.RoomID, err)
	}
	if _, err := emb.GetLocalRoomJSON(int(created.RoomID)); err == nil {
		t.Fatalf("expected GetLocalRoomJSON after delete to fail")
	}
}

func mustJSONQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
