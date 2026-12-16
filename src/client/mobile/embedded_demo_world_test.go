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
			Name           string `json:"name"`
			WorldType      uint8  `json:"worldType"`
			WorldAssetHash string `json:"worldAssetHash"`
			WorldGlbHash   string `json:"worldGlbHash"`
			CoverHash      string `json:"coverHash"`
		} `json:"rooms"`
	}
	if err := json.Unmarshal([]byte(rawStatus), &st); err != nil {
		t.Fatalf("unmarshal status json: %v", err)
	}

	demoCount := 0
	var worldAssetHash, worldGlbHash string
	for _, r := range st.Rooms {
		if r.Name == "Lobby" && r.WorldType != uint8(protocol.WorldTypeDefault) {
			t.Fatalf("expected Lobby worldType=%d, got %d", protocol.WorldTypeDefault, r.WorldType)
		}
		if r.Name == "春季教室 (演示)" {
			demoCount++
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
