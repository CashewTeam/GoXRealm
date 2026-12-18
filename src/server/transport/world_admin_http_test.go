package transport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func dialTestWS(t *testing.T, wsURL string, hello protocol.HelloData) (*websocket.Conn, protocol.WelcomeData) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	raw, _ := protocol.MarshalEnvelope(protocol.TypeHello, 1, hello)
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		_ = conn.CloseNow()
		t.Fatalf("ws write hello: %v", err)
	}
	_, msg, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		t.Fatalf("ws read welcome: %v", err)
	}
	var env protocol.Envelope
	if err := json.Unmarshal(msg, &env); err != nil || env.Type != protocol.TypeWelcome {
		_ = conn.CloseNow()
		t.Fatalf("expected welcome envelope, got %s", string(msg))
	}
	var welcome protocol.WelcomeData
	if err := json.Unmarshal(env.Data, &welcome); err != nil {
		_ = conn.CloseNow()
		t.Fatalf("unmarshal welcome: %v", err)
	}
	return conn, welcome
}

func readUntilSeq(t *testing.T, conn *websocket.Conn, seq uint32) protocol.Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("ws read seq=%d: %v", seq, err)
		}
		var env protocol.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal env: %v", err)
		}
		if env.Seq == seq {
			return env
		}
	}
}

func makeTestPNGBytes(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	c := color.RGBA{R: r, G: g, B: b, A: 255}
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

func TestAdminStreamingWorldUploadAndCrud(t *testing.T) {
	tmp := t.TempDir()
	const (
		adminUUID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		guestUUID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)

	cfg := core.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.EnableLANDiscovery = false
	cfg.AvatarCacheDir = filepath.Join(tmp, "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.WorldsConfigPath = filepath.Join(tmp, "worlds.json")
	cfg.EnableUSDWorlds = true
	cfg.AdminUUIDs = []string{adminUUID}

	coreSrv := core.NewServer(cfg)
	srv := transport.NewServer(coreSrv)
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("transport start: %v", err)
	}
	defer srv.Stop(ctx)

	baseURL := "http://" + srv.Addr()
	wsURL := "ws://" + srv.Addr() + "/ws"

	adminConn, adminWelcome := dialTestWS(t, wsURL, protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            adminUUID,
		Name:            "RemoteAdmin",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	})
	defer adminConn.Close(websocket.StatusNormalClosure, "done")
	if !adminWelcome.IsAdmin || adminWelcome.SessionToken == "" {
		t.Fatalf("expected admin welcome with SessionToken, got %+v", adminWelcome)
	}

	guestConn, guestWelcome := dialTestWS(t, wsURL, protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            guestUUID,
		Name:            "Guest",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	})
	defer guestConn.Close(websocket.StatusNormalClosure, "done")
	if guestWelcome.IsAdmin || guestWelcome.SessionToken == "" {
		t.Fatalf("expected guest welcome with non-admin SessionToken, got %+v", guestWelcome)
	}

	// 1. Non-admin session token MUST be rejected (403) on admin upload endpoints.
	reqGuest, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/admin/world-assets", bytes.NewReader([]byte("PK\x03\x04fake-usdz")))
	reqGuest.Header.Set("X-Session-Token", guestWelcome.SessionToken)
	reqGuest.Header.Set("X-Filename", "Hack.usdz")
	respGuest, err := http.DefaultClient.Do(reqGuest)
	if err != nil {
		t.Fatalf("guest upload req: %v", err)
	}
	respGuest.Body.Close()
	if respGuest.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin upload, got %d", respGuest.StatusCode)
	}

	// 2. Admin streams .usdz + cover image via HTTP.
	usdzPayload := append([]byte("PK\x03\x04"), bytes.Repeat([]byte("USDZ_STREAM_TEST_"), 1024)...)
	reqUpload, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/admin/world-assets", bytes.NewReader(usdzPayload))
	reqUpload.Header.Set("X-Session-Token", adminWelcome.SessionToken)
	reqUpload.Header.Set("X-Filename", "UploadedSky.usdz")
	respUpload, err := http.DefaultClient.Do(reqUpload)
	if err != nil {
		t.Fatalf("admin world upload: %v", err)
	}
	var assetMeta core.WorldAssetMeta
	if err := json.NewDecoder(respUpload.Body).Decode(&assetMeta); err != nil {
		respUpload.Body.Close()
		t.Fatalf("decode asset meta: %v", err)
	}
	respUpload.Body.Close()
	if respUpload.StatusCode != http.StatusCreated || assetMeta.BlobHash == "" || assetMeta.FileName != "UploadedSky.usdz" {
		t.Fatalf("unexpected world upload response: status=%d meta=%+v", respUpload.StatusCode, assetMeta)
	}

	reqCover, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/admin/covers", bytes.NewReader(makeTestPNGBytes(t, 40, 120, 220)))
	reqCover.Header.Set("X-Session-Token", adminWelcome.SessionToken)
	reqCover.Header.Set("X-Filename", "sky.png")
	respCover, err := http.DefaultClient.Do(reqCover)
	if err != nil {
		t.Fatalf("admin cover upload: %v", err)
	}
	var coverResp struct {
		CoverHash string `json:"coverHash"`
		CoverURL  string `json:"coverUrl"`
	}
	_ = json.NewDecoder(respCover.Body).Decode(&coverResp)
	respCover.Body.Close()
	if respCover.StatusCode != http.StatusCreated || coverResp.CoverHash == "" {
		t.Fatalf("unexpected cover upload response: status=%d %+v", respCover.StatusCode, coverResp)
	}

	// 3. Admin sends world_create over WS using uploaded hashes.
	autoRoom := true
	createMsg, _ := protocol.MarshalEnvelope(protocol.TypeWorldCreate, 10, protocol.WorldCreateRequest{
		Name:                     "Sky Island",
		Description:              "Uploaded remotely by admin",
		AutoCreatePersistentRoom: &autoRoom,
		WorldAssetHash:           assetMeta.BlobHash,
		CoverHash:                coverResp.CoverHash,
	})
	if err := adminConn.Write(ctx, websocket.MessageText, createMsg); err != nil {
		t.Fatalf("ws write world_create: %v", err)
	}
	createdEnv := readUntilSeq(t, adminConn, 10)
	if createdEnv.Type != protocol.TypeWorldCreated {
		t.Fatalf("expected world_created, got %s: %s", createdEnv.Type, string(createdEnv.Data))
	}
	var createdData protocol.WorldCreatedData
	_ = json.Unmarshal(createdEnv.Data, &createdData)
	if createdData.World.WorldID == "" || createdData.World.PublicRoomCount != 1 {
		t.Fatalf("unexpected created world: %+v", createdData.World)
	}

	// 4. GET /api/v1/worlds lists xr_default + Sky Island; private room created on Sky Island is hidden from HTTP!
	respWorlds, err := http.Get(baseURL + "/api/v1/worlds")
	if err != nil {
		t.Fatalf("GET /api/v1/worlds: %v", err)
	}
	var worldsResp protocol.WorldsResponse
	_ = json.NewDecoder(respWorlds.Body).Decode(&worldsResp)
	respWorlds.Body.Close()
	if len(worldsResp.Worlds) != 2 {
		t.Fatalf("expected 2 worlds from HTTP GET /api/v1/worlds, got %+v", worldsResp.Worlds)
	}

	privRoom, err := coreSrv.CreateRoomFromRequest(nil, protocol.RoomCreateRequest{
		WorldID:    createdData.World.WorldID,
		Name:       "Hidden VIP",
		Visibility: protocol.RoomVisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create private room: %v", err)
	}
	respPriv, err := http.Get(baseURL + "/api/v1/rooms/" + strconv.FormatUint(uint64(privRoom.RoomID), 10))
	if err != nil {
		t.Fatalf("GET private room: %v", err)
	}
	respPriv.Body.Close()
	if respPriv.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on unauthenticated GET /api/v1/rooms/{privateId}, got %d", respPriv.StatusCode)
	}

	// 5. Admin deletes world over WS -> world + blobs pruned.
	delMsg, _ := protocol.MarshalEnvelope(protocol.TypeWorldDelete, 11, protocol.WorldDeleteRequest{
		WorldID: createdData.World.WorldID,
	})
	if err := adminConn.Write(ctx, websocket.MessageText, delMsg); err != nil {
		t.Fatalf("ws write world_delete: %v", err)
	}
	delEnv := readUntilSeq(t, adminConn, 11)
	if delEnv.Type != protocol.TypeWorldDeleted {
		t.Fatalf("expected world_deleted, got %s: %s", delEnv.Type, string(delEnv.Data))
	}
	if cnt, _ := coreSrv.WorldStore().Stats(); cnt != 0 {
		t.Fatalf("expected WorldStore empty after remote admin world_delete, got %d", cnt)
	}
}
