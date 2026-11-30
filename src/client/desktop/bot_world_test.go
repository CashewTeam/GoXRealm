package desktop

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

func encodeQuadMeshChunk(
	t *testing.T,
	chunkID string,
	tf protocol.Transform,
	minXMm, maxXMm, yMm, minZMm, maxZMm int16,
	semID uint8,
) protocol.XRMeshChunkData {
	t.Helper()
	verts := []int16{
		minXMm, yMm, minZMm,
		maxXMm, yMm, minZMm,
		maxXMm, yMm, maxZMm,
		minXMm, yMm, maxZMm,
	}
	indices := []uint16{0, 2, 1, 0, 3, 2}
	sems := []uint8{semID, semID, semID, semID}
	payload, err := protocol.EncodeXRMeshPayload(verts, indices, sems)
	if err != nil {
		t.Fatalf("EncodeXRMeshPayload(%s) failed: %v", chunkID, err)
	}
	return protocol.XRMeshChunkData{
		ID:         chunkID,
		Transform:  tf,
		PayloadB64: payload,
	}
}

func encodeVerticalQuadChunk(
	t *testing.T,
	chunkID string,
	tf protocol.Transform,
	xMm int16,
	minYMm, maxYMm, minZMm, maxZMm int16,
	semID uint8,
) protocol.XRMeshChunkData {
	t.Helper()
	verts := []int16{
		xMm, minYMm, minZMm,
		xMm, maxYMm, minZMm,
		xMm, maxYMm, maxZMm,
		xMm, minYMm, maxZMm,
	}
	indices := []uint16{0, 1, 2, 0, 2, 3}
	sems := []uint8{semID, semID, semID, semID}
	payload, err := protocol.EncodeXRMeshPayload(verts, indices, sems)
	if err != nil {
		t.Fatalf("EncodeXRMeshPayload(%s) failed: %v", chunkID, err)
	}
	return protocol.XRMeshChunkData{
		ID:         chunkID,
		Transform:  tf,
		PayloadB64: payload,
	}
}

func TestBotWorldSemanticIndexClusterQueryAndReset(t *testing.T) {
	idx := newBotWorldSemanticIndex()
	idx.SetRoomWorld(1, protocol.WorldTypeXR, 10, "PicoHost")

	// Floor: [-3..3, y=0, -3..3] (36 m^2)
	floorChunk := encodeQuadMeshChunk(t, "chunk-floor", protocol.DefaultTransform(), -3000, 3000, 0, -3000, 3000, 1) // FLOOR

	// Table rotated +90deg around Y at (0, 0, 2): local X in [-600..600] (1.2m), local Z in [-300..300] (0.6m)
	// After +90deg Y rotation: X span becomes ~0.6m, Z span becomes ~1.2m around (0, 0.75, 2)
	sHalf := float32(math.Sin(math.Pi / 4))
	cHalf := float32(math.Cos(math.Pi / 4))
	tableChunk := encodeQuadMeshChunk(
		t,
		"chunk-table",
		protocol.Transform{Pos: [3]float32{0, 0.75, 2}, Rot: [4]float32{0, sHalf, 0, cHalf}},
		-600, 600, 0, -300, 300,
		7, // TABLE
	)

	// Chair on the right side (-X in local yaw=0 frame since right = [-cos(0), sin(0)] = [-1, 0])
	// At (-1.5, 0.45, 0)
	chairChunk := encodeQuadMeshChunk(
		t,
		"chunk-chair",
		protocol.Transform{Pos: [3]float32{-1.5, 0.45, 0}, Rot: [4]float32{0, 0, 0, 1}},
		-250, 250, 0, -250, 250,
		9, // CHAIR
	)

	// Wall far away at X=4.0m
	wallChunk := encodeVerticalQuadChunk(
		t,
		"chunk-wall",
		protocol.DefaultTransform(),
		4000, 0, 2500, -2000, 2000,
		3, // WALL
	)

	idx.ApplySync(protocol.XRWorldSyncData{
		RoomID:      1,
		Revision:    5,
		Reset:       true,
		MeshUpserts: []protocol.XRMeshChunkData{floorChunk, tableChunk, chairChunk, wallChunk},
	})

	// Query from origin facing +Z (yaw = 0)
	res := idx.Query(botWorldSemanticsQuery{
		Origin:            "self",
		RefPos:            [3]float32{0, 0, 0},
		RefYaw:            0,
		HasYaw:            true,
		IncludeStructural: true,
		MaxObjects:        20,
	})
	if res.WorldType != protocol.WorldTypeXR || res.ChunkCount != 4 || res.TotalObjectCount != 4 {
		t.Fatalf("unexpected query header: %+v", res)
	}
	if res.FloorY == nil || math.Abs(float64(*res.FloorY)) > 0.01 {
		t.Fatalf("expected floorY ~0, got %v", res.FloorY)
	}
	if res.RoomBounds == nil || res.RoomBounds.Max[0] < 3.99 {
		t.Fatalf("expected roomBounds maxX >= 4.0, got %+v", res.RoomBounds)
	}
	if res.SemanticCounts["TABLE"] != 1 || res.SemanticCounts["CHAIR"] != 1 || res.SemanticCounts["FLOOR"] != 1 || res.SemanticCounts["WALL"] != 1 {
		t.Fatalf("unexpected semanticCounts: %+v", res.SemanticCounts)
	}

	// Filter non-structural objects within 2.5m
	nearNonStruct := idx.Query(botWorldSemanticsQuery{
		Origin:            "self",
		RefPos:            [3]float32{0, 0, 0},
		RefYaw:            0,
		HasYaw:            true,
		Radius:            2.5,
		IncludeStructural: false,
	})
	if nearNonStruct.ReturnedCount != 2 {
		t.Fatalf("expected 2 non-structural objects within 2.5m, got %d (%+v)", nearNonStruct.ReturnedCount, nearNonStruct.Objects)
	}

	var sawTable, sawChair bool
	for _, obj := range nearNonStruct.Objects {
		switch obj.Semantic {
		case "TABLE":
			sawTable = true
			if obj.SemanticZh != "桌子" || obj.Direction != "正前方" {
				t.Fatalf("expected TABLE 正前方, got %+v", obj)
			}
			// Rotated +90deg Y: size should be ~0.6m x 0 x 1.2m
			if math.Abs(float64(obj.Size[0])-0.6) > 0.05 || math.Abs(float64(obj.Size[2])-1.2) > 0.05 {
				t.Fatalf("rotated TABLE size mismatch: got %+v", obj.Size)
			}
		case "CHAIR":
			sawChair = true
			if obj.SemanticZh != "椅子" || obj.Direction != "右侧" {
				t.Fatalf("expected CHAIR 右侧, got %+v", obj)
			}
		}
	}
	if !sawTable || !sawChair {
		t.Fatalf("missing expected objects: sawTable=%v sawChair=%v", sawTable, sawChair)
	}

	// Filter by Chinese semantic name "桌子"
	onlyTable := idx.Query(botWorldSemanticsQuery{
		Origin:            "room",
		Semantics:         []string{"桌子"},
		IncludeStructural: true,
	})
	if onlyTable.ReturnedCount != 1 || onlyTable.Objects[0].Semantic != "TABLE" {
		t.Fatalf("Chinese semantic filter failed: %+v", onlyTable)
	}

	// Nearby context with speaker standing near the chair at (-1.8, 0, 0.2)
	spPos := [3]float32{-1.8, 0, 0.2}
	nearby := idx.BuildNearbyContext([3]float32{0, 0, 0}, 0, &spPos, "Alice", 3.5)
	if nearby == nil || len(nearby.AroundSelf) == 0 || len(nearby.AroundSpeaker) == 0 {
		t.Fatalf("expected populated nearby context around bot and speaker, got %+v", nearby)
	}
	if !strings.Contains(nearby.SummaryText, "桌子") || !strings.Contains(nearby.SummaryText, "Alice附近") {
		t.Fatalf("unexpected nearby summary text: %q", nearby.SummaryText)
	}

	// Remove chair chunk
	idx.ApplySync(protocol.XRWorldSyncData{
		RoomID:      1,
		Revision:    6,
		MeshRemoved: []string{"chunk-chair"},
	})
	afterRemove := idx.Query(botWorldSemanticsQuery{Origin: "room", IncludeStructural: true})
	if afterRemove.ChunkCount != 3 || afterRemove.SemanticCounts["CHAIR"] != 0 {
		t.Fatalf("expected chair removed, got chunkCount=%d counts=%+v", afterRemove.ChunkCount, afterRemove.SemanticCounts)
	}

	// Switching world back to Default clears chunks
	idx.SetRoomWorld(1, protocol.WorldTypeDefault, 0, "")
	if ctxNil := idx.BuildNearbyContext([3]float32{0, 0, 0}, 0, nil, "", 3.5); ctxNil != nil {
		t.Fatalf("expected nil nearby context in Default world, got %+v", ctxNil)
	}
}

func TestBotAPIChatTranscriptAndMCPWorldSemanticsIntegration(t *testing.T) {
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

	// Verify Default world does NOT attach nearbyWorld to chat or transcripts
	b.botGateway.RecordChat(protocol.ChatBroadcastData{
		PlayerID:  2,
		Name:      "Bob",
		Text:      "hi in default world",
		Timestamp: 1000,
	})
	evsDefault, _, _ := b.botGateway.pollEvents(0, 10)
	if len(evsDefault) != 1 {
		t.Fatalf("expected 1 chat event, got %d", len(evsDefault))
	}
	chatRecDefault, ok := evsDefault[0].Data.(botChatRecord)
	if !ok || chatRecDefault.NearbyWorld != nil {
		t.Fatalf("expected nil NearbyWorld in Default world, got %+v", evsDefault[0].Data)
	}

	// Load XR world chunks and place Bot at (0, 0, 0) facing +Z
	b.setLocalTransform(protocol.DefaultTransform())
	b.botGateway.SetRoomWorld(1, protocol.WorldTypeXR, 2, "Bob")
	b.botGateway.ApplyXRWorldSync(protocol.XRWorldSyncData{
		RoomID:   1,
		Revision: 2,
		Reset:    true,
		MeshUpserts: []protocol.XRMeshChunkData{
			encodeQuadMeshChunk(t, "floor", protocol.DefaultTransform(), -3000, 3000, 0, -3000, 3000, 1),
			encodeQuadMeshChunk(t, "table", protocol.Transform{Pos: [3]float32{0, 0.75, 1.4}, Rot: [4]float32{0, 0, 0, 1}}, -600, 600, 0, -350, 350, 7),
			encodeVerticalQuadChunk(t, "door", protocol.DefaultTransform(), 2000, 0, 2100, -450, 450, 4),
		},
	})

	// Incoming chat & ASR transcript must automatically carry nearbyWorld
	b.botGateway.RecordChat(protocol.ChatBroadcastData{
		PlayerID:  2,
		Name:      "Bob",
		Text:      "Look at the table",
		Timestamp: 2000,
	})
	b.botGateway.RecordTranscript(botVoiceTranscript{
		UtteranceID: "utt-1",
		PlayerID:    2,
		Name:        "Bob",
		Text:        "Can you walk to the door?",
		DurationMs:  1200,
		RoomID:      1,
		StartedAt:   2100,
		EndedAt:     3300,
	})
	b.botGateway.RecordUtterance(botUtteranceMeta{
		ID:         "utt-1",
		PlayerID:   2,
		Name:       "Bob",
		Reason:     "silence",
		DurationMs: 1200,
	})

	evs, _, _ := b.botGateway.pollEvents(1, 20)
	if len(evs) != 3 {
		t.Fatalf("expected 3 XR events, got %d", len(evs))
	}
	chatXR, ok := evs[0].Data.(botChatRecord)
	if !ok || chatXR.NearbyWorld == nil || !strings.Contains(chatXR.NearbyWorld.SummaryText, "桌子") {
		t.Fatalf("expected XR chat NearbyWorld with table, got %+v", evs[0].Data)
	}
	trXR, ok := evs[1].Data.(botVoiceTranscript)
	if !ok || trXR.NearbyWorld == nil || !strings.Contains(trXR.NearbyWorld.SummaryText, "门") {
		t.Fatalf("expected XR transcript NearbyWorld with door, got %+v", evs[1].Data)
	}
	uttXR, ok := evs[2].Data.(botUtteranceMeta)
	if !ok || uttXR.NearbyWorld == nil || uttXR.NearbyWorld.ChunkCount != 3 {
		t.Fatalf("expected XR utterance NearbyWorld, got %+v", evs[2].Data)
	}

	// Test HTTP GET /api/v1/bot/world/semantics
	httpRec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodGet, "/api/v1/bot/world/semantics?origin=self&includeStructural=false&semantics=TABLE,DOOR", nil)
	httpReq.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(httpRec, httpReq)
	if httpRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/bot/world/semantics status = %d: %s", httpRec.Code, httpRec.Body.String())
	}
	var httpRes botWorldSemanticsResult
	if err := json.Unmarshal(httpRec.Body.Bytes(), &httpRes); err != nil {
		t.Fatal(err)
	}
	if httpRes.ReturnedCount != 2 || httpRes.WorldType != protocol.WorldTypeXR {
		t.Fatalf("unexpected HTTP world semantics response: %+v", httpRes)
	}

	// Test MCP vrm_bot_get_world_semantics
	mcpRec := postMCP(handler, tok, `{
		"jsonrpc":"2.0",
		"id":10,
		"method":"tools/call",
		"params":{
			"name":"vrm_bot_get_world_semantics",
			"arguments":{"origin":"point","point":[2.0,1.0,0.0],"radius":1.5,"includeStructural":false}
		}
	}`)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("MCP tools/call status = %d", mcpRec.Code)
	}
	var rpcResp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(mcpRec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatal(err)
	}
	if rpcResp.Result.IsError || len(rpcResp.Result.Content) == 0 {
		t.Fatalf("unexpected MCP semantics error: %+v", rpcResp)
	}
	var mcpWorldRes botWorldSemanticsResult
	if err := json.Unmarshal([]byte(rpcResp.Result.Content[0].Text), &mcpWorldRes); err != nil {
		t.Fatal(err)
	}
	if mcpWorldRes.ReturnedCount != 1 || mcpWorldRes.Objects[0].Semantic != "DOOR" {
		t.Fatalf("expected only DOOR near [2,1,0], got %+v", mcpWorldRes)
	}

	// Test MCP vrm_bot_get_world_semantics invalid player origin gives clear error
	badPlayerRec := postMCP(handler, tok, `{
		"jsonrpc":"2.0",
		"id":11,
		"method":"tools/call",
		"params":{
			"name":"vrm_bot_get_world_semantics",
			"arguments":{"origin":"player","playerId":999}
		}
	}`)
	if !strings.Contains(badPlayerRec.Body.String(), `"isError":true`) || !strings.Contains(badPlayerRec.Body.String(), "not found") {
		t.Fatalf("expected helpful player not found error, got %s", badPlayerRec.Body.String())
	}

	// Test MCP vrm_bot_get_state includes world summary
	stateRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"vrm_bot_get_state","arguments":{"chatLimit":5}}}`)
	if stateRec.Code != http.StatusOK {
		t.Fatalf("MCP get_state status = %d", stateRec.Code)
	}
	var stateRPC struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(stateRec.Body.Bytes(), &stateRPC); err != nil {
		t.Fatal(err)
	}
	if stateRPC.Result.IsError || len(stateRPC.Result.Content) == 0 {
		t.Fatalf("unexpected MCP get_state error: %+v", stateRPC)
	}
	var statePayload struct {
		World struct {
			WorldTypeName  string         `json:"worldTypeName"`
			ChunkCount     int            `json:"chunkCount"`
			SemanticCounts map[string]int `json:"semanticCounts"`
		} `json:"world"`
	}
	if err := json.Unmarshal([]byte(stateRPC.Result.Content[0].Text), &statePayload); err != nil {
		t.Fatal(err)
	}
	if statePayload.World.WorldTypeName != "XR" || statePayload.World.ChunkCount != 3 || statePayload.World.SemanticCounts["TABLE"] != 1 {
		t.Fatalf("expected vrm_bot_get_state to include XR world summary, got %+v", statePayload.World)
	}
}
