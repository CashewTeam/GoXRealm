package desktop

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

func TestBotPhotoStoreRecordHTTPMCPAndAckLifecycle(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	handler := b.botGateway.Handler()
	tok := b.botAuthToken()

	// Seed XR world semantics so photo records also capture spatial context.
	b.setLocalTransform(protocol.DefaultTransform())
	b.botGateway.SetRoomWorld(1, protocol.WorldTypeXR, 2, "PicoUser")
	b.botGateway.ApplyXRWorldSync(protocol.XRWorldSyncData{
		RoomID:   1,
		Revision: 1,
		Reset:    true,
		MeshUpserts: []protocol.XRMeshChunkData{
			encodeQuadMeshChunk(t, "floor", protocol.DefaultTransform(), -3000, 3000, 0, -3000, 3000, 1),
			encodeQuadMeshChunk(t, "table", protocol.Transform{Pos: [3]float32{0, 0.75, 1.2}, Rot: [4]float32{0, 0, 0, 1}}, -500, 500, 0, -300, 300, 7),
		},
	})

	fakeJpeg := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xff, 0xd9}
	b.botGateway.RecordPhoto(protocol.PlayerPhotoBroadcastData{
		PhotoID:   "photo-2-1001",
		PlayerID:  2,
		Name:      "PicoUser",
		MimeType:  "image/jpeg",
		Width:     800,
		Height:    600,
		ImageB64:  base64.StdEncoding.EncodeToString(fakeJpeg),
		Timestamp: 1796029000000,
	})

	// 1. Event log must include the published photo topic event.
	evs, _, _ := b.botGateway.pollEvents(0, 10)
	if len(evs) != 1 || evs[0].Topic != "photo" || evs[0].Type != "player_photo" {
		t.Fatalf("expected 1 photo event, got %+v", evs)
	}
	photoRec, ok := evs[0].Data.(botPhotoRecord)
	if !ok {
		t.Fatalf("expected botPhotoRecord payload, got %T", evs[0].Data)
	}
	if photoRec.Consumed || photoRec.FilePath == "" || !strings.HasSuffix(photoRec.FilePath, ".jpg") {
		t.Fatalf("unexpected saved photo record: %+v", photoRec)
	}
	diskBytes, err := os.ReadFile(photoRec.FilePath)
	if err != nil || !bytes.Equal(diskBytes, fakeJpeg) {
		t.Fatalf("saved disk file mismatch: err=%v len=%d", err, len(diskBytes))
	}
	if photoRec.NearbyWorld == nil || !strings.Contains(photoRec.NearbyWorld.SummaryText, "桌子") {
		t.Fatalf("expected NearbyWorld context on photo record, got %+v", photoRec.NearbyWorld)
	}

	// 2. HTTP GET /api/v1/bot/photos?unconsumed=true lists it, download endpoint serves raw JPEG.
	listRec := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos?unconsumed=true", nil)
	listReq.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "photo-2-1001") {
		t.Fatalf("GET /api/v1/bot/photos failed: %d %s", listRec.Code, listRec.Body.String())
	}

	dlRec := httptest.NewRecorder()
	dlReq := httptest.NewRequest(http.MethodGet, photoRec.DownloadURL, nil)
	dlReq.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), fakeJpeg) {
		t.Fatalf("GET %s failed: %d len=%d", photoRec.DownloadURL, dlRec.Code, dlRec.Body.Len())
	}

	// 3. MCP vrm_bot_get_photos returns inline image block + metadata text block.
	mcpRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"vrm_bot_get_photos","arguments":{"unconsumedOnly":true,"includeImage":true}}}`)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("MCP get_photos status = %d", mcpRec.Code)
	}
	var rpcResp struct {
		Result struct {
			IsError bool              `json:"isError"`
			Content []mcpContentBlock `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(mcpRec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatal(err)
	}
	if rpcResp.Result.IsError || len(rpcResp.Result.Content) != 2 || rpcResp.Result.Content[0].Type != "image" {
		t.Fatalf("expected image+text blocks from vrm_bot_get_photos, got %+v", rpcResp)
	}

	// 4. Ack marks consumed so unconsumed=true becomes empty.
	ackRec := httptest.NewRecorder()
	ackReq := httptest.NewRequest(http.MethodPost, "/api/v1/bot/photos/ack", strings.NewReader(`{"ids":["photo-2-1001"]}`))
	ackReq.Header.Set("Authorization", "Bearer "+tok)
	ackReq.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK || !strings.Contains(ackRec.Body.String(), `"acked":1`) {
		t.Fatalf("POST /api/v1/bot/photos/ack failed: %d %s", ackRec.Code, ackRec.Body.String())
	}

	afterAckRec := httptest.NewRecorder()
	afterAckReq := httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos?unconsumed=true", nil)
	afterAckReq.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(afterAckRec, afterAckReq)
	var afterPayload struct {
		Photos []botPhotoRecord `json:"photos"`
	}
	if err := json.Unmarshal(afterAckRec.Body.Bytes(), &afterPayload); err != nil {
		t.Fatal(err)
	}
	if len(afterPayload.Photos) != 0 {
		t.Fatalf("expected 0 unconsumed photos after ack, got %+v", afterPayload.Photos)
	}
}
