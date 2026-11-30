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

func TestValidateLoopbackListenAddr(t *testing.T) {
	valid := []string{"127.0.0.1:25600", "localhost:25600", "[::1]:25600", "127.0.0.1:0"}
	for _, addr := range valid {
		if _, err := validateLoopbackListenAddr(addr); err != nil {
			t.Fatalf("expected %q to be valid, got error: %v", addr, err)
		}
	}

	invalid := []string{"", "0.0.0.0:25600", "192.168.1.10:25600", "example.com:25600", "127.0.0.1:99999", "127.0.0.1"}
	for _, addr := range invalid {
		if _, err := validateLoopbackListenAddr(addr); err == nil {
			t.Fatalf("expected %q to be rejected", addr)
		}
	}
}

func TestValidateBotLocalFile(t *testing.T) {
	dir := t.TempDir()
	goodVrma := filepath.Join(dir, "wave.vrma")
	if err := os.WriteFile(goodVrma, []byte("GLTF_VRMA_DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	badExt := filepath.Join(dir, "script.bat")
	if err := os.WriteFile(badExt, []byte("echo hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyFile := filepath.Join(dir, "empty.vrm")
	if err := os.WriteFile(emptyFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := validateBotLocalFile(goodVrma, []string{".vrma"}, maxBotVRMAFileSize); err != nil {
		t.Fatalf("expected valid vrma file, got %v", err)
	}
	if _, _, err := validateBotLocalFile(badExt, []string{".vrma", ".vrm"}, maxBotVRMAFileSize); err == nil {
		t.Fatal("expected bad extension to fail")
	}
	if _, _, err := validateBotLocalFile(emptyFile, []string{".vrm"}, maxBotVRMFileSize); err == nil {
		t.Fatal("expected empty file to fail")
	}
	if _, _, err := validateBotLocalFile(goodVrma, []string{".vrma"}, 4); err == nil {
		t.Fatal("expected oversized file to fail")
	}
	if _, _, err := validateBotLocalFile(dir, []string{".vrma"}, maxBotVRMAFileSize); err == nil {
		t.Fatal("expected directory to fail")
	}
}

func TestBotAPIGatewayAuthAndNoCORS(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	handler := b.botGateway.Handler()

	// Missing Bearer token -> 401 and zero permissive CORS headers
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bot/state", nil)
	req.Header.Set("Origin", "https://evil.example")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", rec.Code)
	}
	if cors := rec.Header().Get("Access-Control-Allow-Origin"); cors != "" {
		t.Fatalf("unexpected CORS header: %q", cors)
	}

	// Wrong token -> 401
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/bot/state", nil)
	reqBad.Header.Set("Authorization", "Bearer wrong-token")
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", recBad.Code)
	}

	// Valid Bearer token -> 200
	token := b.botAuthToken()
	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/bot/state?includeAssets=true", nil)
	reqOK.Header.Set("Authorization", "Bearer "+token)
	reqOK.Header.Set("Origin", "https://evil.example")
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200 (%s)", recOK.Code, recOK.Body.String())
	}
	if cors := recOK.Header().Get("Access-Control-Allow-Origin"); cors != "" {
		t.Fatalf("authenticated response must not include CORS header, got %q", cors)
	}
}

func TestBotAPIGatewayEventsPaginationAndState(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	seq1 := b.botGateway.PublishEvent("players", "player_join", map[string]any{"playerId": 2})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{PlayerID: 2, Name: "Alice", Text: "Hi!", Timestamp: 1234})
	b.botGateway.PublishEvent("lifecycle", "seat_updated", map[string]any{"seatIndex": 3})

	token := b.botAuthToken()
	handler := b.botGateway.Handler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bot/events?sinceSeq="+strconvItoa(seq1)+"&limit=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("events status = %d, want 200", rec.Code)
	}
	var evResp struct {
		Events  []botEvent `json:"events"`
		LastSeq uint64     `json:"lastSeq"`
		HasMore bool       `json:"hasMore"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &evResp); err != nil {
		t.Fatal(err)
	}
	if len(evResp.Events) != 1 || evResp.Events[0].Type != "chat" || !evResp.HasMore {
		t.Fatalf("unexpected events pagination response: %+v", evResp)
	}

	recState := httptest.NewRecorder()
	reqState := httptest.NewRequest(http.MethodGet, "/api/v1/bot/state?chatLimit=10&includeAssets=true", nil)
	reqState.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(recState, reqState)
	if recState.Code != http.StatusOK {
		t.Fatalf("state status = %d, want 200", recState.Code)
	}
	var stResp map[string]any
	if err := json.Unmarshal(recState.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if _, ok := stResp["assets"]; !ok {
		t.Fatalf("expected assets in state when includeAssets=true: %v", stResp)
	}
	chats, ok := stResp["recentChat"].([]any)
	if !ok || len(chats) != 1 {
		t.Fatalf("expected 1 recent chat entry, got %#v", stResp["recentChat"])
	}
}

func TestBotAPIGatewayWebSocketAndRPCActions(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	// Start simulated frontend loopback WS control channel
	bridgeSrv := httptest.NewServer(http.HandlerFunc(b.handleWS))
	defer bridgeSrv.Close()
	bridgeWSURL := "ws" + strings.TrimPrefix(bridgeSrv.URL, "http")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	feConn, _, err := websocket.Dial(ctx, bridgeWSURL, nil)
	if err != nil {
		t.Fatalf("dial bridge ws failed: %v", err)
	}
	defer feConn.Close(websocket.StatusNormalClosure, "done")

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !b.botStatusSnapshot().RPCConnected {
		time.Sleep(10 * time.Millisecond)
	}

	moveInputCh := make(chan string, 4)
	lastMethodCh := make(chan string, 8)
	lastVrmaTokenCh := make(chan string, 2)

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
				Data      map[string]any `json:"data"`
			}
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			if env.Type == "bot_move_input" {
				raw, _ := json.Marshal(env.Data)
				moveInputCh <- string(raw)
				continue
			}
			if env.Type != "rpc_req" {
				continue
			}
			lastMethodCh <- env.Method
			if env.Method == "bot.vrma" {
				if tok, _ := env.Params["token"].(string); tok != "" {
					lastVrmaTokenCh <- tok
				}
			}
			resp, _ := json.Marshal(map[string]any{
				"type":      "rpc_resp",
				"requestId": env.RequestID,
				"ok":        true,
				"data":      map[string]any{"handled": env.Method},
			})
			_ = feConn.Write(ctx, websocket.MessageText, resp)
		}
	}()

	// Start real botAPIGateway listener on ephemeral loopback port
	boundAddr, err := b.botGateway.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start bot gateway failed: %v", err)
	}
	token := b.botAuthToken()

	// 1. Connect /api/v1/bot/ws?topics=chat and verify hello handshake + topic filtering + ping/pong + move_input forwarding
	wsURL := "ws://" + boundAddr + "/api/v1/bot/ws?topics=chat&token=" + token
	botConn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial bot ws failed: %v", err)
	}
	defer botConn.Close(websocket.StatusNormalClosure, "done")

	_, helloMsg, err := botConn.Read(ctx)
	if err != nil || !strings.Contains(string(helloMsg), `"type":"hello"`) {
		t.Fatalf("expected initial hello frame, got %q (%v)", string(helloMsg), err)
	}

	b.botGateway.PublishEvent("players", "player_join", map[string]any{"playerId": 99})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{PlayerID: 99, Name: "Bob", Text: "Only chat should pass", Timestamp: 1})

	_, wsMsg, err := botConn.Read(ctx)
	if err != nil {
		t.Fatalf("read bot ws failed: %v", err)
	}
	if !strings.Contains(string(wsMsg), `"topic":"chat"`) || !strings.Contains(string(wsMsg), "Only chat should pass") {
		t.Fatalf("expected filtered chat event, got: %s", string(wsMsg))
	}

	if err := botConn.Write(ctx, websocket.MessageText, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatal(err)
	}
	_, pongMsg, err := botConn.Read(ctx)
	if err != nil || !strings.Contains(string(pongMsg), `"type":"pong"`) {
		t.Fatalf("expected pong, got %q (%v)", string(pongMsg), err)
	}

	if err := botConn.Write(ctx, websocket.MessageText, []byte(`{"type":"move_input","moveX":0,"moveZ":1,"sprint":true}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case mi := <-moveInputCh:
		if !strings.Contains(mi, `"moveZ":1`) {
			t.Fatalf("unexpected move_input forwarded to frontend: %s", mi)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bot_move_input on bridge WS")
	}

	// 2. Test HTTP REST -> RPC forwarding for motion/move, motion/action, expression, vrma
	vrmaPath := filepath.Join(tmp, "dance.vrma")
	if err := os.WriteFile(vrmaPath, []byte("VRMA_BYTES_123"), 0o644); err != nil {
		t.Fatal(err)
	}
	vrmaBody, _ := json.Marshal(map[string]any{
		"action":   "play",
		"filePath": vrmaPath,
		"loop":     false,
	})

	requests := []struct {
		path   string
		body   string
		method string
	}{
		{"/api/v1/bot/motion/move", `{"mode":"move_to","x":2,"z":-1,"sprint":true}`, "bot.motion.move"},
		{"/api/v1/bot/motion/action", `{"posture":"crouch","jump":true}`, "bot.motion.action"},
		{"/api/v1/bot/expression", `{"blends":{"happy":0.9},"durationMs":2000}`, "bot.expression.set"},
		{"/api/v1/bot/vrma", string(vrmaBody), "bot.vrma"},
	}

	httpClient := &http.Client{Timeout: 3 * time.Second}
	for _, tc := range requests {
		httpReq, _ := http.NewRequest(http.MethodPost, "http://"+boundAddr+tc.path, strings.NewReader(tc.body))
		httpReq.Header.Set("Authorization", "Bearer "+token)
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			t.Fatalf("POST %s failed: %v", tc.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s status = %d, want 200", tc.path, resp.StatusCode)
		}
		select {
		case m := <-lastMethodCh:
			if m != tc.method {
				t.Fatalf("RPC method = %q, want %q", m, tc.method)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for RPC %s", tc.method)
		}
	}

	// Verify the temporary VRMA HTTP route returns the validated file bytes cleanly
	vrmaToken := <-lastVrmaTokenCh
	vrmaRec := httptest.NewRecorder()
	vrmaReq := httptest.NewRequest(http.MethodGet, "/bridge/bot/vrma/"+vrmaToken, nil)
	vrmaReq.SetPathValue("token", vrmaToken)
	b.handleBotVrmaGet(vrmaRec, vrmaReq)
	if vrmaRec.Code != http.StatusOK || vrmaRec.Body.String() != "VRMA_BYTES_123" {
		t.Fatalf("handleBotVrmaGet = %d (%q), want 200 VRMA_BYTES_123", vrmaRec.Code, vrmaRec.Body.String())
	}
}

func TestBotTogglePortConflictReturns409(t *testing.T) {
	tmp := t.TempDir()
	win1 := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer win1.Stop()

	boundAddr, err := win1.botGateway.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	win2 := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  false,
		APIAddrOverride: boundAddr,
	})
	defer win2.Stop()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/bridge/bot/toggle", strings.NewReader(`{"active":true}`))
	win2.handleBotToggle(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("port conflict toggle status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	if win2.isBotActive() {
		t.Fatal("win2 botActive must remain false when port bind fails")
	}
}

func strconvItoa(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestBotAPIGatewayVisionEndpoint(t *testing.T) {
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

	fakeJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46, 0xff, 0xd9}
	fakeB64 := base64.StdEncoding.EncodeToString(fakeJPEG)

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
			if env.Method == "bot.vision.capture" {
				resp, _ := json.Marshal(map[string]any{
					"type":      "rpc_resp",
					"requestId": env.RequestID,
					"ok":        true,
					"data": map[string]any{
						"mimeType":     "image/jpeg",
						"width":        env.Params["width"],
						"height":       env.Params["height"],
						"mode":         env.Params["mode"],
						"imageBase64":  fakeB64,
						"cameraPos":    []float64{0, 1.5, 0},
						"cameraTarget": []float64{0, 1.5, 1},
						"visiblePlayers": []map[string]any{
							{"playerId": 2, "name": "Alice", "distance": 2.4, "bearingDeg": 0},
						},
						"capturedAt": 123456,
					},
				})
				_ = feConn.Write(ctx, websocket.MessageText, resp)
			}
		}
	}()

	handler := b.botGateway.Handler()
	tok := b.botAuthToken()

	// Invalid mode -> 400
	recBadMode := httptest.NewRecorder()
	reqBadMode := httptest.NewRequest(http.MethodGet, "/api/v1/bot/vision?mode=invalid", nil)
	reqBadMode.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recBadMode, reqBadMode)
	if recBadMode.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode status = %d, want 400", recBadMode.Code)
	}

	// look_at missing playerId -> 400
	recMissingID := httptest.NewRecorder()
	reqMissingID := httptest.NewRequest(http.MethodGet, "/api/v1/bot/vision?mode=look_at", nil)
	reqMissingID.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recMissingID, reqMissingID)
	if recMissingID.Code != http.StatusBadRequest {
		t.Fatalf("look_at missing playerId status = %d, want 400", recMissingID.Code)
	}

	// format=json -> structured payload
	recJSON := httptest.NewRecorder()
	reqJSON := httptest.NewRequest(http.MethodGet, "/api/v1/bot/vision?mode=first_person&width=320&height=180&format=json", nil)
	reqJSON.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recJSON, reqJSON)
	if recJSON.Code != http.StatusOK || !strings.Contains(recJSON.Body.String(), fakeB64) {
		t.Fatalf("vision format=json = %d (%s)", recJSON.Code, recJSON.Body.String())
	}

	// Default raw binary JPEG + metadata headers
	recRaw := httptest.NewRecorder()
	reqRaw := httptest.NewRequest(http.MethodGet, "/api/v1/bot/vision?mode=overview", nil)
	reqRaw.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recRaw, reqRaw)
	if recRaw.Code != http.StatusOK ||
		recRaw.Header().Get("Content-Type") != "image/jpeg" ||
		recRaw.Header().Get("X-Vision-Mode") != "overview" ||
		len(recRaw.Body.Bytes()) != len(fakeJPEG) {
		t.Fatalf("vision raw jpeg failed: code=%d ct=%q len=%d", recRaw.Code, recRaw.Header().Get("Content-Type"), len(recRaw.Body.Bytes()))
	}
}

func TestBotEventsFilterTopicsAndExcludeSelf(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	b.botGateway.PublishEvent("players", "player_join", map[string]any{"playerId": 2})
	b.botGateway.PublishEvent("chat", "chat", botChatRecord{
		PlayerID:  1,
		Name:      "BotSelf",
		Text:      "My own echo",
		Timestamp: 1000,
		IsSelf:    true,
		RoomID:    3,
		SeatIndex: 1,
	})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{
		PlayerID:  2,
		Name:      "Alice",
		Text:      "Hello Bot",
		Timestamp: 1001,
	})

	handler := b.botGateway.Handler()
	tok := b.botAuthToken()

	// Filter topics=chat & excludeSelf=true -> only Alice's message returns
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bot/events?sinceSeq=0&topics=chat&excludeSelf=true", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("events status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var resp struct {
		Events    []botEvent `json:"events"`
		LastSeq   uint64     `json:"lastSeq"`
		HasMore   bool       `json:"hasMore"`
		Truncated bool       `json:"truncated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Events) != 1 || resp.Events[0].Type != "chat" || resp.HasMore || resp.Truncated {
		t.Fatalf("unexpected filtered events response: %+v", resp)
	}
	dataMap, _ := resp.Events[0].Data.(map[string]any)
	if dataMap["text"] != "Hello Bot" || dataMap["isSelf"] != false {
		t.Fatalf("unexpected chat record fields: %+v", dataMap)
	}
	if _, ok := dataMap["roomId"]; !ok {
		t.Fatalf("expected roomId field on botChatRecord: %+v", dataMap)
	}

	// Invalid sinceSeq -> 400
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/bot/events?sinceSeq=abc", nil)
	reqBad.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid sinceSeq status = %d, want 400", recBad.Code)
	}

	// Fill past maxBotEventHistory to verify truncated=true
	for i := 0; i < maxBotEventHistory+10; i++ {
		b.botGateway.PublishEvent("players", "tick", map[string]any{"i": i})
	}
	recTrunc := httptest.NewRecorder()
	reqTrunc := httptest.NewRequest(http.MethodGet, "/api/v1/bot/events?sinceSeq=1&topics=players", nil)
	reqTrunc.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recTrunc, reqTrunc)
	var truncResp struct {
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(recTrunc.Body.Bytes(), &truncResp); err != nil {
		t.Fatal(err)
	}
	if !truncResp.Truncated {
		t.Fatal("expected truncated=true when events older than ring buffer are requested")
	}
}

func TestBotWSReplayExcludeSelfAndHello(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	boundAddr, err := b.botGateway.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tok := b.botAuthToken()

	// 1. Reject invalid sinceSeq with 400 before WS upgrade
	reqBad, _ := http.NewRequest(http.MethodGet, "http://"+boundAddr+"/api/v1/bot/ws?sinceSeq=notanumber", nil)
	reqBad.Header.Set("Authorization", "Bearer "+tok)
	badRes, err := (&http.Client{Timeout: 2 * time.Second}).Do(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid sinceSeq WS status = %d, want 400", badRes.StatusCode)
	}

	// 2. Seed pre-connect events: self chat + remote chat + player join
	seqBefore := b.botGateway.PublishEvent("players", "player_join", map[string]any{"playerId": 2})
	b.botGateway.PublishEvent("chat", "chat", botChatRecord{
		PlayerID:  1,
		Name:      "BotSelf",
		Text:      "Self replay ignored",
		Timestamp: 100,
		IsSelf:    true,
		RoomID:    1,
	})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{
		PlayerID:  2,
		Name:      "Alice",
		Text:      "Replay me",
		Timestamp: 101,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws://" + boundAddr + "/api/v1/bot/ws?topics=chat&excludeSelf=true&sinceSeq=" + strconvItoa(seqBefore) + "&token=" + tok
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	// Expect hello first with replayed=1
	_, rawHello, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var helloEnv struct {
		Type string `json:"type"`
		Data struct {
			Replayed    int      `json:"replayed"`
			Truncated   bool     `json:"truncated"`
			ExcludeSelf bool     `json:"excludeSelf"`
			Topics      []string `json:"topics"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawHello, &helloEnv); err != nil {
		t.Fatal(err)
	}
	if helloEnv.Type != "hello" || helloEnv.Data.Replayed != 1 || helloEnv.Data.Truncated || !helloEnv.Data.ExcludeSelf {
		t.Fatalf("unexpected hello envelope: %s", string(rawHello))
	}

	// Next frame must be Alice's replayed chat (self chat filtered)
	_, rawReplay, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawReplay), "Replay me") || strings.Contains(string(rawReplay), "Self replay ignored") {
		t.Fatalf("unexpected replayed event: %s", string(rawReplay))
	}

	// Live events: self chat ignored, remote chat delivered
	b.botGateway.PublishEvent("chat", "chat", botChatRecord{
		PlayerID:  1,
		Name:      "BotSelf",
		Text:      "Live self ignored",
		Timestamp: 102,
		IsSelf:    true,
		RoomID:    1,
	})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{
		PlayerID:  2,
		Name:      "Alice",
		Text:      "Live remote delivered",
		Timestamp: 103,
	})

	_, rawLive, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawLive), "Live remote delivered") {
		t.Fatalf("expected live remote chat event, got: %s", string(rawLive))
	}
}

func TestBotWSLaggedWarning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	clientCh := make(chan *botWSClient, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c := newBotWSClient(conn, []string{"chat"}, false)
		// Fill sendCh completely before starting writeLoop, then push 3 more to trigger dropped counter.
		for i := 0; i < cap(c.sendCh)+3; i++ {
			c.sendJSON(map[string]any{"type": "chat", "i": i})
		}
		clientCh <- c
		c.writeLoop(r.Context())
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	<-clientCh
	_, rawFirst, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var lagEnv struct {
		Type string `json:"type"`
		Data struct {
			Dropped uint64 `json:"dropped"`
			Hint    string `json:"hint"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawFirst, &lagEnv); err != nil {
		t.Fatal(err)
	}
	if lagEnv.Type != "lagged" || lagEnv.Data.Dropped != 3 || !strings.Contains(lagEnv.Data.Hint, "/api/v1/bot/events") {
		t.Fatalf("expected lagged frame with dropped=3, got: %s", string(rawFirst))
	}
}

func TestDesktopAndBotEditionsIsolation(t *testing.T) {
	tmp := t.TempDir()

	// 1. Desktop edition: Bot inactive by default and toggle-on returns 403
	desk := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		Edition:         "desktop",
		StartInBotMode:  true, // Edition="desktop" enforces Bot inactive
		APIAddrOverride: "127.0.0.1:0",
	})
	defer desk.Stop()

	deskSnap := desk.botStatusSnapshot()
	if deskSnap.Active || deskSnap.Edition != "desktop" {
		t.Fatalf("unexpected desktop edition snapshot: %+v", deskSnap)
	}
	recDesk := httptest.NewRecorder()
	reqDesk := httptest.NewRequest(http.MethodPost, "/bridge/bot/toggle", strings.NewReader(`{"active":true}`))
	desk.handleBotToggle(recDesk, reqDesk)
	if recDesk.Code != http.StatusForbidden || desk.isBotActive() {
		t.Fatalf("desktop toggle active=true status=%d active=%v, want 403 false", recDesk.Code, desk.isBotActive())
	}

	// 2. Standalone Bot edition: Bot active by default and toggle-off returns 400
	bot := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "bot_client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		Edition:         "bot",
		StartInBotMode:  false, // Edition="bot" enforces Bot active
		APIAddrOverride: "127.0.0.1:0",
	})
	defer bot.Stop()

	botSnap := bot.botStatusSnapshot()
	if !botSnap.Active || botSnap.Edition != "bot" {
		t.Fatalf("unexpected bot edition snapshot: %+v", botSnap)
	}
	recBot := httptest.NewRecorder()
	reqBot := httptest.NewRequest(http.MethodPost, "/bridge/bot/toggle", strings.NewReader(`{"active":false}`))
	bot.handleBotToggle(recBot, reqBot)
	if recBot.Code != http.StatusBadRequest || !bot.isBotActive() {
		t.Fatalf("bot toggle active=false status=%d active=%v, want 400 true", recBot.Code, bot.isBotActive())
	}
}

func TestBotWSGatewayIDRestartResetsReplay(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "bot_client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		Edition:         "bot",
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	boundAddr, err := b.botGateway.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tok := b.botAuthToken()

	// Seed 5 events on the new gateway so currentLastSeq=5 while a reconnecting client
	// might still hold sinceSeq=2 (< 5) from the previous Bot process.
	b.botGateway.RecordChat(protocol.ChatBroadcastData{PlayerID: 2, Name: "Alice", Text: "Msg1", Timestamp: 1})
	b.botGateway.PublishEvent("players", "player_join", map[string]any{"playerId": 2})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{PlayerID: 2, Name: "Alice", Text: "Msg2", Timestamp: 2})
	b.botGateway.RecordChat(protocol.ChatBroadcastData{PlayerID: 2, Name: "Alice", Text: "Msg3", Timestamp: 3})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws://" + boundAddr + "/api/v1/bot/ws?topics=chat&excludeSelf=true&sinceSeq=2&gatewayId=old-gateway-id&token=" + tok
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	_, rawHello, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var helloEnv struct {
		Type string `json:"type"`
		Data struct {
			GatewayID string `json:"gatewayId"`
			SeqReset  bool   `json:"seqReset"`
			Replayed  int    `json:"replayed"`
			LastSeq   uint64 `json:"lastSeq"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawHello, &helloEnv); err != nil {
		t.Fatal(err)
	}
	if helloEnv.Type != "hello" || helloEnv.Data.GatewayID == "" || !helloEnv.Data.SeqReset || helloEnv.Data.Replayed != 3 {
		t.Fatalf("expected seqReset=true & replayed=3 with non-empty gatewayId, got: %s", string(rawHello))
	}

	_, firstMsg, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(firstMsg), "Msg1") {
		t.Fatalf("expected Msg1 to be replayed after gatewayId mismatch reset, got: %s", string(firstMsg))
	}
}

func TestBotAPIStatusEndpointValidationAndClear(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "bot_client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		Edition:         "bot",
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	handler := b.botGateway.Handler()
	token := b.botAuthToken()

	// 1. Disconnected returns 409 Conflict for valid thinking status request.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bot/status", strings.NewReader(`{"thinking":true,"text":"思考中"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("disconnected POST /api/v1/bot/status = %d, want 409", rec.Code)
	}

	// 2. Invalid status returns 400 Bad Request.
	recInvalid := httptest.NewRecorder()
	reqInvalid := httptest.NewRequest(http.MethodPost, "/api/v1/bot/status", strings.NewReader(`{"status":"dancing"}`))
	reqInvalid.Header.Set("Authorization", "Bearer "+token)
	reqInvalid.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(recInvalid, reqInvalid)
	if recInvalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid status POST /api/v1/bot/status = %d, want 400", recInvalid.Code)
	}

	// 3. clearThinkingIfActive swaps thinkingActive from true -> false safely even when disconnected.
	b.botGateway.thinkingActive.Store(true)
	b.botGateway.clearThinkingIfActive()
	if b.botGateway.thinkingActive.Load() {
		t.Fatalf("expected thinkingActive to be cleared")
	}
}
