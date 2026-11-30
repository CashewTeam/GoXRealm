package desktop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vrmlanserver/src/shared/protocol"
)

func postMCP(handler http.Handler, token, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	return rec
}

func TestBotMCPAuthProtocolAndToolsList(t *testing.T) {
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

	// 1. Bearer auth enforced on /mcp
	if rec := postMCP(handler, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token /mcp status = %d, want 401", rec.Code)
	}
	if rec := postMCP(handler, "bad-token", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token /mcp status = %d, want 401", rec.Code)
	}

	// 2. initialize + notifications/initialized + ping + bad json + unknown method
	initRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if initRec.Code != http.StatusOK || !strings.Contains(initRec.Body.String(), "vrm-bot-mcp") {
		t.Fatalf("initialize failed: %d %s", initRec.Code, initRec.Body.String())
	}

	notifRec := postMCP(handler, tok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if notifRec.Code != http.StatusAccepted {
		t.Fatalf("notifications/initialized status = %d, want 202", notifRec.Code)
	}

	pingRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if pingRec.Code != http.StatusOK || !strings.Contains(pingRec.Body.String(), `"result":{}`) {
		t.Fatalf("ping failed: %d %s", pingRec.Code, pingRec.Body.String())
	}

	badRec := postMCP(handler, tok, `{not json`)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "-32700") {
		t.Fatalf("parse error response = %d %s", badRec.Code, badRec.Body.String())
	}

	unknownRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`)
	if unknownRec.Code != http.StatusOK || !strings.Contains(unknownRec.Body.String(), "-32601") {
		t.Fatalf("unknown method response = %d %s", unknownRec.Code, unknownRec.Body.String())
	}

	// 3. tools/list must expose all 14 high-cohesion vrm_bot_* tools with annotations
	listRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d", listRec.Code)
	}
	var listResp struct {
		Result struct {
			Tools []mcpTool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Result.Tools) != 14 {
		t.Fatalf("tools count = %d, want 14", len(listResp.Result.Tools))
	}
	expectedTools := map[string]bool{
		"vrm_bot_get_state":           false,
		"vrm_bot_get_world_semantics": false,
		"vrm_bot_get_vision":          false,
		"vrm_bot_get_photos":          false,
		"vrm_bot_poll_events":         false,
		"vrm_bot_session":             false,
		"vrm_bot_seat":                false,
		"vrm_bot_set_avatar":          false,
		"vrm_bot_move":                false,
		"vrm_bot_action":              false,
		"vrm_bot_expression":          false,
		"vrm_bot_vrma":                false,
		"vrm_bot_send_chat":           false,
		"vrm_bot_voice":               false,
	}
	for _, tool := range listResp.Result.Tools {
		if _, ok := expectedTools[tool.Name]; !ok {
			t.Fatalf("unexpected tool %q", tool.Name)
		}
		expectedTools[tool.Name] = true
		if tool.Annotations == nil {
			t.Fatalf("tool %q missing annotations", tool.Name)
		}
	}
	for name, seen := range expectedTools {
		if !seen {
			t.Fatalf("missing expected tool %q", name)
		}
	}
}

func TestBotMCPToolCallsVisionEventsAndErrorGuidance(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	bridgeSrv := httptest.NewServer(http.HandlerFunc(b.handleWS))
	defer bridgeSrv.Close()
	bridgeWSURL := "ws" + strings.TrimPrefix(bridgeSrv.URL, "http")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	feConn, _, err := websocket.Dial(ctx, bridgeWSURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer feConn.Close(websocket.StatusNormalClosure, "done")

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !b.botStatusSnapshot().RPCConnected {
		time.Sleep(10 * time.Millisecond)
	}

	fakeJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0xff, 0xd9}
	fakeJPEGB64 := base64.StdEncoding.EncodeToString(fakeJPEG)

	go func() {
		for {
			mt, data, err := feConn.Read(ctx)
			if err != nil {
				return
			}
			if mt != websocket.MessageText {
				continue
			}
			var env struct {
				Type      string         `json:"type"`
				RequestID string         `json:"requestId"`
				Method    string         `json:"method"`
				Params    map[string]any `json:"params"`
			}
			if json.Unmarshal(data, &env) != nil || env.Type != "rpc_req" {
				continue
			}
			var respData any = map[string]any{"handled": env.Method}
			if env.Method == "bot.vision.capture" {
				respData = map[string]any{
					"mimeType":     "image/jpeg",
					"width":        640,
					"height":       360,
					"mode":         env.Params["mode"],
					"imageBase64":  fakeJPEGB64,
					"cameraPos":    []float64{0, 1.5, 0},
					"cameraTarget": []float64{0, 1.5, 1},
					"visiblePlayers": []map[string]any{
						{"playerId": 2, "name": "Alice", "distance": 1.8},
					},
					"capturedAt": 999,
				}
			}
			resp, _ := json.Marshal(map[string]any{
				"type":      "rpc_resp",
				"requestId": env.RequestID,
				"ok":        true,
				"data":      respData,
			})
			_ = feConn.Write(ctx, websocket.MessageText, resp)
		}
	}()

	// Seed bounded VAD utterance event so poll_events(includeAudioBase64=true) embeds wavBase64
	wavBytes := encodePCM16ToWAV(makeLoudPCM16(3, 8000), botVoiceSampleRate)
	b.botAudio.storeUtterance(&storedBotUtterance{
		Meta: botUtteranceMeta{ID: "utt-mcp-1", PlayerID: 2, Name: "Alice", DurationMs: 60, Bytes: len(wavBytes)},
		WAV:  wavBytes,
	})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{PlayerID: 2, Name: "Alice", Text: "Hello MCP!", Timestamp: 1})

	handler := b.botGateway.Handler()
	tok := b.botAuthToken()

	// 1. vrm_bot_get_vision returns multi-modal image block + metadata text block
	visRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"vrm_bot_get_vision","arguments":{"mode":"first_person"}}}`)
	var visResp struct {
		Result mcpCallToolResult `json:"result"`
	}
	if err := json.Unmarshal(visRec.Body.Bytes(), &visResp); err != nil {
		t.Fatal(err)
	}
	if visResp.Result.IsError || len(visResp.Result.Content) != 2 ||
		visResp.Result.Content[0].Type != "image" ||
		visResp.Result.Content[0].MimeType != "image/jpeg" ||
		visResp.Result.Content[0].Data != fakeJPEGB64 ||
		!strings.Contains(visResp.Result.Content[1].Text, "Alice") {
		t.Fatalf("unexpected vrm_bot_get_vision result: %+v", visResp.Result)
	}

	// 2. vrm_bot_poll_events with includeAudioBase64 returns chat + inline wavBase64
	pollRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"vrm_bot_poll_events","arguments":{"sinceSeq":0,"includeAudioBase64":true}}}`)
	var pollResp struct {
		Result mcpCallToolResult `json:"result"`
	}
	if err := json.Unmarshal(pollRec.Body.Bytes(), &pollResp); err != nil {
		t.Fatal(err)
	}
	pollText := pollResp.Result.Content[0].Text
	if pollResp.Result.IsError || !strings.Contains(pollText, "Hello MCP!") || !strings.Contains(pollText, `"wavBase64"`) {
		t.Fatalf("expected chat & wavBase64 in vrm_bot_poll_events: %s", pollText)
	}

	// 2b. vrm_bot_poll_events with topics=['chat'] & excludeSelf=true filters self chat and non-chat topics
	b.botGateway.PublishEvent("chat", "chat", botChatRecord{
		PlayerID: 1, Name: "BotSelf", Text: "Self echo hidden", IsSelf: true, RoomID: 1,
	})
	pollFilteredRec := postMCP(handler, tok, `{"jsonrpc":"2.0","id":110,"method":"tools/call","params":{"name":"vrm_bot_poll_events","arguments":{"sinceSeq":0,"topics":["chat"],"excludeSelf":true}}}`)
	var pollFilteredResp struct {
		Result mcpCallToolResult `json:"result"`
	}
	if err := json.Unmarshal(pollFilteredRec.Body.Bytes(), &pollFilteredResp); err != nil {
		t.Fatal(err)
	}
	filteredText := pollFilteredResp.Result.Content[0].Text
	if pollFilteredResp.Result.IsError || !strings.Contains(filteredText, "Hello MCP!") || strings.Contains(filteredText, "Self echo hidden") || strings.Contains(filteredText, "voice_utterance") {
		t.Fatalf("expected filtered chat only in vrm_bot_poll_events: %s", filteredText)
	}

	// 3. vrm_bot_vrma play + vrm_bot_move + vrm_bot_expression + vrm_bot_action
	vrmaFile := filepath.Join(tmp, "wave.vrma")
	if err := os.WriteFile(vrmaFile, []byte("VRMA_MCP_TEST"), 0o644); err != nil {
		t.Fatal(err)
	}
	vrmaReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "vrm_bot_vrma",
			"arguments": map[string]any{"action": "play", "filePath": vrmaFile, "loop": false},
		},
	})
	if rec := postMCP(handler, tok, string(vrmaReq)); strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("vrm_bot_vrma failed: %s", rec.Body.String())
	}

	for _, call := range []string{
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"vrm_bot_move","arguments":{"mode":"move_to","x":1,"z":2}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"vrm_bot_action","arguments":{"posture":"crouch","jump":true}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"vrm_bot_expression","arguments":{"blends":{"happy":0.8},"durationMs":1500}}}`,
	} {
		rec := postMCP(handler, tok, call)
		if strings.Contains(rec.Body.String(), `"isError":true`) {
			t.Fatalf("tool call failed unexpectedly: %s -> %s", call, rec.Body.String())
		}
	}

	// 4. Actionable error guidance (isError: true) on disconnected chat/seat/voice and invalid args
	errorCalls := []struct {
		body        string
		expectSubstr string
	}{
		{`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"vrm_bot_send_chat","arguments":{"text":"hi"}}}`, "vrm_bot_session"},
		{`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"vrm_bot_seat","arguments":{"action":"select","seatIndex":1}}}`, "vrm_bot_session"},
		{`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"vrm_bot_voice","arguments":{"action":"speak","wavPath":"x.wav"}}}`, "vrm_bot_session"},
		{`{"jsonrpc":"2.0","id":23,"method":"tools/call","params":{"name":"vrm_bot_vrma","arguments":{"action":"play","filePath":"bad.exe"}}}`, ".vrma"},
		{`{"jsonrpc":"2.0","id":24,"method":"tools/call","params":{"name":"unknown_tool","arguments":{}}}`, "tools/list"},
	}
	for _, tc := range errorCalls {
		rec := postMCP(handler, tok, tc.body)
		var out struct {
			Result mcpCallToolResult `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if !out.Result.IsError || len(out.Result.Content) == 0 || !strings.Contains(out.Result.Content[0].Text, tc.expectSubstr) {
			t.Fatalf("expected isError containing %q, got %+v", tc.expectSubstr, out.Result)
		}
	}
}
