package core

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"vrmlanserver/src/shared/protocol"
)

func sendBrowserControl(t *testing.T, srv *Server, playerID uint32, seq uint32, req protocol.BrowserControlRequest) {
	t.Helper()
	raw, err := protocol.MarshalEnvelope(protocol.TypeBrowserControl, seq, req)
	if err != nil {
		t.Fatalf("marshal browser_control: %v", err)
	}
	srv.HandleTextMessage(playerID, raw)
}

func decodeBrowserState(t *testing.T, s *mockSender) protocol.BrowserStateData {
	t.Helper()
	env := decodeLastEnvelope(t, s)
	if env.Type != protocol.TypeBrowserState {
		t.Fatalf("expected %s, got %s (%s)", protocol.TypeBrowserState, env.Type, string(env.Data))
	}
	var st protocol.BrowserStateData
	if err := json.Unmarshal(env.Data, &st); err != nil {
		t.Fatalf("unmarshal browser_state: %v", err)
	}
	return st
}

func senderTextCount(s *mockSender) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.texts)
}

func TestBrowserControlClaimTakeoverAndPlayback(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	srv := NewServer(cfg)

	sA := &mockSender{}
	pA, wA, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000101",
		Name:            "Alice",
		ClientType:      protocol.ClientTypeXR,
	}, sA)
	if err != nil {
		t.Fatalf("register Alice: %v", err)
	}
	if wA.Browser != nil {
		t.Fatalf("expected nil browser snapshot on fresh room, got %+v", wA.Browser)
	}

	sB := &mockSender{}
	pB, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000102",
		Name:            "Bob",
		ClientType:      protocol.ClientTypeDesktop,
	}, sB)
	if err != nil {
		t.Fatalf("register Bob: %v", err)
	}

	clearTexts(sA)
	clearTexts(sB)

	// 1. Alice opens Bilibili video -> first-open-takes-control, broadcasts to both Alice and Bob.
	sendBrowserControl(t, srv, pA.ID, 1, protocol.BrowserControlRequest{
		Action:       protocol.BrowserActionNavigate,
		URL:          "https://www.bilibili.com/video/BV1xx411c7mD",
		Title:        "Test Video",
		HasVideo:     true,
		Playing:      true,
		PositionSec:  12.5,
		DurationSec:  300.0,
		PlaybackRate: 1.0,
	})

	stA := decodeBrowserState(t, sA)
	stB := decodeBrowserState(t, sB)
	if stA != stB {
		t.Fatalf("expected identical broadcast to all members, A=%+v B=%+v", stA, stB)
	}
	if !stA.Active || stA.RoomID != protocol.LobbyRoomID || stA.Revision != 1 {
		t.Fatalf("unexpected active/room/rev: %+v", stA)
	}
	if stA.ControllerPlayerID != pA.ID || stA.ControllerName != "Alice" {
		t.Fatalf("expected Alice as controller, got %+v", stA)
	}
	if stA.URL != "https://www.bilibili.com/video/BV1xx411c7mD" || !stA.HasVideo || !stA.Playing || stA.PositionSec != 12.5 || stA.DurationSec != 300.0 {
		t.Fatalf("unexpected media fields: %+v", stA)
	}
	if stA.ServerTimeMs <= 0 {
		t.Fatalf("expected server-stamped ServerTimeMs > 0, got %d", stA.ServerTimeMs)
	}

	// 2. Non-controller Bob sends heartbeat -> must be ignored (cannot steal control).
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pB.ID, 2, protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionHeartbeat,
		HasVideo:    true,
		Playing:     false,
		PositionSec: 99.0,
	})
	if senderTextCount(sA) != 0 || senderTextCount(sB) != 0 {
		t.Fatalf("expected non-controller heartbeat to be ignored, got A=%d B=%d", senderTextCount(sA), senderTextCount(sB))
	}

	// 3. Non-admin Bob directly issues pause -> immediately claims control!
	sendBrowserControl(t, srv, pB.ID, 3, protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionPause,
		HasVideo:    true,
		PositionSec: 45.0,
		DurationSec: 300.0,
	})
	stPause := decodeBrowserState(t, sA)
	if stPause.ControllerPlayerID != pB.ID || stPause.ControllerName != "Bob" || stPause.Playing || stPause.PositionSec != 45.0 || stPause.Revision != 2 {
		t.Fatalf("expected Bob pause takeover rev=2, got %+v", stPause)
	}

	// 4. Alice explicitly clicks take_control -> claims control without losing URL/media state.
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pA.ID, 4, protocol.BrowserControlRequest{
		Action: protocol.BrowserActionTakeControl,
	})
	stTake := decodeBrowserState(t, sB)
	if stTake.ControllerPlayerID != pA.ID || stTake.ControllerName != "Alice" || stTake.URL != "https://www.bilibili.com/video/BV1xx411c7mD" || stTake.Revision != 3 {
		t.Fatalf("expected Alice take_control rev=3 preserving URL, got %+v", stTake)
	}

	// 5. Bob seeks directly -> claims control and updates position.
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pB.ID, 5, protocol.BrowserControlRequest{
		Action:       protocol.BrowserActionSeek,
		Playing:      true,
		PositionSec:  120.0,
		DurationSec:  300.0,
		PlaybackRate: 1.5,
	})
	stSeek := decodeBrowserState(t, sA)
	if stSeek.ControllerPlayerID != pB.ID || !stSeek.Playing || stSeek.PositionSec != 120.0 || stSeek.PlaybackRate != 1.5 || stSeek.Revision != 4 {
		t.Fatalf("unexpected seek takeover state: %+v", stSeek)
	}

	// 6. Controller Bob releases control -> controller cleared, URL & Active preserved.
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pB.ID, 6, protocol.BrowserControlRequest{
		Action: protocol.BrowserActionReleaseControl,
	})
	stRel := decodeBrowserState(t, sA)
	if !stRel.Active || stRel.ControllerPlayerID != 0 || stRel.ControllerName != "" || stRel.URL != "https://www.bilibili.com/video/BV1xx411c7mD" || stRel.Revision != 5 {
		t.Fatalf("unexpected release_control state: %+v", stRel)
	}

	// 7. Alice closes shared browser -> Active=false, Revision keeps increasing monotonically.
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pA.ID, 7, protocol.BrowserControlRequest{
		Action: protocol.BrowserActionClose,
	})
	stClose := decodeBrowserState(t, sB)
	if stClose.Active || stClose.URL != "" || stClose.ControllerPlayerID != 0 || stClose.Revision != 6 {
		t.Fatalf("unexpected close state: %+v", stClose)
	}
}

func TestBrowserURLValidationAndTruncation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	srv := NewStandaloneServer(cfg)

	sA := &mockSender{}
	pA, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000201",
		Name:            "Alice",
		ClientType:      protocol.ClientTypeXR,
	}, sA)
	if err != nil {
		t.Fatalf("register Alice: %v", err)
	}
	sB := &mockSender{}
	_, _, err = srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000202",
		Name:            "Bob",
		ClientType:      protocol.ClientTypeDesktop,
	}, sB)
	if err != nil {
		t.Fatalf("register Bob: %v", err)
	}

	invalidURLs := []string{
		"",
		"javascript:alert(1)",
		"JAVASCRIPT:void(0)",
		"file:///etc/passwd",
		"content://com.android.providers/file",
		"data:text/html,<script>alert(1)</script>",
		"bilibili://video/BV123",
		"about:blank",
		"ftp://example.com/file.mp4",
		"https://",
		"https://www.bilibili.com.example.org/",
		"https://fakebilibili.com/",
		"https://www.bilibili.com@evil.example/",
		"https://evil.example@www.bilibili.com/",
		"https://mail.qq.com/",
		"https://www.bilibili.com:8080/",
		"http://127.0.0.1/",
		"https://example.org/?site=www.bilibili.com",
		"http://example.com/\r\nInjected",
	}
	for i, bad := range invalidURLs {
		clearTexts(sA)
		clearTexts(sB)
		sendBrowserControl(t, srv, pA.ID, uint32(10+i), protocol.BrowserControlRequest{
			Action: protocol.BrowserActionNavigate,
			URL:    bad,
		})
		errEnv := decodeLastEnvelope(t, sA)
		if errEnv.Type != protocol.TypeError || !strings.Contains(string(errEnv.Data), "INVALID_BROWSER_URL") {
			t.Fatalf("bad URL %q: expected INVALID_BROWSER_URL error, got %s %s", bad, errEnv.Type, string(errEnv.Data))
		}
		if senderTextCount(sB) != 0 {
			t.Fatalf("bad URL %q should not broadcast to peer", bad)
		}
	}

	// Overlong valid HTTPS URL & overlong Unicode title should be trimmed cleanly.
	clearTexts(sA)
	clearTexts(sB)
	longURL := "https://www.bilibili.com/video/BV1xx411c7mD?q=" + strings.Repeat("a", protocol.MaxBrowserURLLen+200)
	longTitle := strings.Repeat("哔", protocol.MaxBrowserTitleRunes+50)
	sendBrowserControl(t, srv, pA.ID, 50, protocol.BrowserControlRequest{
		Action: protocol.BrowserActionNavigate,
		URL:    longURL,
		Title:  longTitle,
	})
	st := decodeBrowserState(t, sB)
	if len(st.URL) != protocol.MaxBrowserURLLen {
		t.Fatalf("expected URL trimmed to %d bytes, got %d", protocol.MaxBrowserURLLen, len(st.URL))
	}
	if !utf8.ValidString(st.URL) {
		t.Fatalf("trimmed URL is not valid UTF-8")
	}
	if len([]rune(st.Title)) != protocol.MaxBrowserTitleRunes {
		t.Fatalf("expected title trimmed to %d runes, got %d", protocol.MaxBrowserTitleRunes, len([]rune(st.Title)))
	}

	// Unknown action -> INVALID_BROWSER_CONTROL error.
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pA.ID, 51, protocol.BrowserControlRequest{
		Action: "exec_script",
	})
	errEnv := decodeLastEnvelope(t, sA)
	if errEnv.Type != protocol.TypeError || !strings.Contains(string(errEnv.Data), "INVALID_BROWSER_CONTROL") {
		t.Fatalf("expected INVALID_BROWSER_CONTROL error, got %s %s", errEnv.Type, string(errEnv.Data))
	}
	if senderTextCount(sB) != 0 {
		t.Fatalf("unknown action should not broadcast to peer")
	}
}

func TestBrowserLiveStreamSeekSuppression(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	srv := NewServer(cfg)

	sA := &mockSender{}
	pA, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000301",
		Name:            "Alice",
		ClientType:      protocol.ClientTypeXR,
	}, sA)
	if err != nil {
		t.Fatalf("register Alice: %v", err)
	}
	sB := &mockSender{}
	pB, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000302",
		Name:            "Bob",
		ClientType:      protocol.ClientTypeDesktop,
	}, sB)
	if err != nil {
		t.Fatalf("register Bob: %v", err)
	}
	clearTexts(sA)
	clearTexts(sB)

	// Navigate to a live stream with non-zero pos/duration -> server must clear PositionSec & DurationSec.
	sendBrowserControl(t, srv, pA.ID, 1, protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionNavigate,
		URL:         "https://live.bilibili.com/21452505",
		Title:       "Bilibili Live",
		HasVideo:    true,
		IsLive:      true,
		Playing:     true,
		PositionSec: 321.5,
		DurationSec: 9999.0,
	})
	st := decodeBrowserState(t, sB)
	if !st.IsLive || !st.HasVideo || st.PositionSec != 0 || st.DurationSec != 0 {
		t.Fatalf("expected live stream PositionSec=0 DurationSec=0, got %+v", st)
	}
	revAfterNav := st.Revision

	// Heartbeat with IsLive=true must also keep PositionSec=0 and DurationSec=0.
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pA.ID, 2, protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionHeartbeat,
		HasVideo:    true,
		IsLive:      true,
		Playing:     true,
		PositionSec: 500.0,
		DurationSec: 1000.0,
	})
	stHB := decodeBrowserState(t, sB)
	if !stHB.IsLive || stHB.PositionSec != 0 || stHB.DurationSec != 0 || stHB.Revision != revAfterNav+1 {
		t.Fatalf("expected live heartbeat to clear pos/dur, got %+v", stHB)
	}

	// Attempt to seek on live stream (by controller OR another member) -> must be completely ignored!
	clearTexts(sA)
	clearTexts(sB)
	sendBrowserControl(t, srv, pA.ID, 3, protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionSeek,
		IsLive:      true,
		Playing:     true,
		PositionSec: 42.0,
		DurationSec: 120.0,
	})
	sendBrowserControl(t, srv, pB.ID, 4, protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionSeek,
		Playing:     true,
		PositionSec: 77.0,
	})
	if senderTextCount(sA) != 0 || senderTextCount(sB) != 0 {
		t.Fatalf("expected live seek to be ignored with zero broadcasts, got A=%d B=%d", senderTextCount(sA), senderTextCount(sB))
	}
}

func TestBrowserLateJoinerSnapshotControllerLeaveAndEmptyReset(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	srv := NewServer(cfg)

	room2, err := srv.CreateRoom("Cinema", 6)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	sA := &mockSender{}
	pA, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000401",
		Name:            "Alice",
		ClientType:      protocol.ClientTypeXR,
		RoomID:          room2.RoomID,
	}, sA)
	if err != nil {
		t.Fatalf("register Alice: %v", err)
	}
	sendBrowserControl(t, srv, pA.ID, 1, protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionNavigate,
		URL:         "https://www.bilibili.com/video/BV1GJ411x7h7",
		Title:       "Cinema Clip",
		HasVideo:    true,
		Playing:     true,
		PositionSec: 33.0,
		DurationSec: 212.0,
	})

	// 1. Late joiner Bob connects directly into room2 -> WelcomeData.Browser contains active snapshot!
	sB := &mockSender{}
	pB, wB, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000402",
		Name:            "Bob",
		ClientType:      protocol.ClientTypeDesktop,
		RoomID:          room2.RoomID,
	}, sB)
	if err != nil {
		t.Fatalf("register Bob: %v", err)
	}
	if wB.Browser == nil || !wB.Browser.Active || wB.Browser.URL != "https://www.bilibili.com/video/BV1GJ411x7h7" || wB.Browser.ControllerPlayerID != pA.ID {
		t.Fatalf("expected WelcomeData.Browser snapshot for Bob, got %+v", wB.Browser)
	}

	// 2. Social-mode Charlie joins room2 via JoinRoom -> RoomSwitchedData.Browser contains active snapshot!
	sC := &mockSender{}
	pC, wC, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000403",
		Name:            "Charlie",
		ClientType:      protocol.ClientTypeXR,
		Mode:            protocol.SessionModeSocial,
	}, sC)
	if err != nil {
		t.Fatalf("register Charlie: %v", err)
	}
	if wC.Browser != nil {
		t.Fatalf("expected nil browser in social-mode welcome, got %+v", wC.Browser)
	}
	switchedC, err := srv.JoinRoom(pC.ID, room2.RoomID)
	if err != nil {
		t.Fatalf("Charlie JoinRoom: %v", err)
	}
	if switchedC.Browser == nil || !switchedC.Browser.Active || switchedC.Browser.URL != "https://www.bilibili.com/video/BV1GJ411x7h7" || switchedC.Browser.ControllerPlayerID != pA.ID {
		t.Fatalf("expected RoomSwitchedData.Browser snapshot for Charlie, got %+v", switchedC.Browser)
	}

	// 3. Controller Alice switches to Lobby #0 -> Cinema clears ControllerPlayerID/Name, keeps Active & URL, broadcasts to Bob & Charlie!
	clearTexts(sB)
	clearTexts(sC)
	switchedA, err := srv.SwitchRoom(pA.ID, protocol.LobbyRoomID)
	if err != nil {
		t.Fatalf("Alice SwitchRoom: %v", err)
	}
	if switchedA.Browser != nil {
		t.Fatalf("expected Lobby #0 to have no active browser, got %+v", switchedA.Browser)
	}
	stLeaveB := decodeBrowserState(t, sB)
	stLeaveC := decodeBrowserState(t, sC)
	if stLeaveB != stLeaveC {
		t.Fatalf("expected identical controller-leave broadcast, B=%+v C=%+v", stLeaveB, stLeaveC)
	}
	if !stLeaveB.Active || stLeaveB.ControllerPlayerID != 0 || stLeaveB.ControllerName != "" || stLeaveB.URL != "https://www.bilibili.com/video/BV1GJ411x7h7" {
		t.Fatalf("expected Active & URL preserved with cleared controller on leave, got %+v", stLeaveB)
	}

	// 4. Bob takes control, then disconnects (UnregisterPlayer) -> controller cleared again for Charlie.
	clearTexts(sC)
	sendBrowserControl(t, srv, pB.ID, 10, protocol.BrowserControlRequest{
		Action: protocol.BrowserActionTakeControl,
	})
	stBobCtrl := decodeBrowserState(t, sC)
	if stBobCtrl.ControllerPlayerID != pB.ID {
		t.Fatalf("expected Bob controller, got %+v", stBobCtrl)
	}
	clearTexts(sC)
	srv.UnregisterPlayer(pB.ID, "disconnect")
	stAfterDisc := decodeBrowserState(t, sC)
	if !stAfterDisc.Active || stAfterDisc.ControllerPlayerID != 0 || stAfterDisc.URL != "https://www.bilibili.com/video/BV1GJ411x7h7" {
		t.Fatalf("expected cleared controller after UnregisterPlayer, got %+v", stAfterDisc)
	}

	// 5. Last player Charlie leaves room2 -> room2 becomes empty -> browserState must reset (Active=false).
	if _, err := srv.LeaveRoom(pC.ID, "room_leave"); err != nil {
		t.Fatalf("Charlie LeaveRoom: %v", err)
	}
	// Next player joining room2 should see nil Browser snapshot.
	sD := &mockSender{}
	_, wD, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000404",
		Name:            "Dave",
		ClientType:      protocol.ClientTypeXR,
		RoomID:          room2.RoomID,
	}, sD)
	if err != nil {
		t.Fatalf("register Dave: %v", err)
	}
	if wD.Browser != nil {
		t.Fatalf("expected browserState reset after room became empty, got %+v", wD.Browser)
	}
}

func TestPermanentRoomBrowserExpiresOnlyAfterContinuousVacancy(t *testing.T) {
	for _, kind := range []string{"lobby", "built-in", "custom-world"} {
		t.Run(kind, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.AvatarCacheDir = t.TempDir()
			srv := NewServer(cfg)
			room := srv.rooms[protocol.LobbyRoomID]
			if kind != "lobby" {
				room = newRoom(1, kind, 6, protocol.RoomLayoutRound, protocol.WorldTypeUSD)
				room.SetPersistent(true)
				room.SetBuiltInDemo(kind == "built-in")
				srv.rooms[room.ID] = room
			}
			hello := protocol.HelloData{
				ProtocolVersion: protocol.ProtocolVersion,
				UUID:            "00000000-0000-4000-8000-000000000501",
				Name:            "Alice", ClientType: protocol.ClientTypeXR, RoomID: room.ID,
			}
			player, _, err := srv.RegisterPlayer(hello, &mockSender{})
			if err != nil {
				t.Fatal(err)
			}
			const url = "https://v.qq.com/watch"
			sendBrowserControl(t, srv, player.ID, 1, protocol.BrowserControlRequest{
				Action: protocol.BrowserActionNavigate, URL: url, HasVideo: true, PositionSec: 15,
			})
			srv.UnregisterPlayer(player.ID, "disconnect")
			first := srv.emptyTimers[room.ID]
			if first.timer == nil {
				t.Fatal("no browser cleanup scheduled")
			}
			player, welcome, err := srv.RegisterPlayer(hello, &mockSender{})
			if err != nil {
				t.Fatal(err)
			}
			if b := welcome.Browser; b == nil || b.URL != url || b.ControllerPlayerID != 0 || b.PositionSec != 15 {
				t.Fatalf("lost playback or kept departed controller: %+v", b)
			}
			if _, armed := srv.emptyTimers[room.ID]; armed {
				t.Fatal("returning player did not cancel cleanup")
			}
			other := room.ID + 1
			sendBrowserControl(t, srv, player.ID, 2, protocol.BrowserControlRequest{
				Action: protocol.BrowserActionClose, RoomID: &other,
			})
			if _, err := srv.LeaveRoom(player.ID, "leave"); err != nil {
				t.Fatal(err)
			}
			// Fire the callbacks directly so the test does not need to sleep for a minute.
			srv.onEmptyRoomTimerExpired(room.ID, first.gen)
			second := srv.emptyTimers[room.ID]
			if second.timer == nil || room.BrowserStateSnapshot() == nil {
				t.Fatal("stale control or timer cleared the new session")
			}
			second.timer.Stop()
			srv.onEmptyRoomTimerExpired(room.ID, second.gen)
			if srv.rooms[room.ID] != room || room.BrowserStateSnapshot() != nil {
				t.Fatal("expiry must clear only the browser")
			}
		})
	}
}

func TestPublicBrowserVisibilityAndControls(t *testing.T) {
	room := newRoom(8, "Test", 4, protocol.RoomLayoutRound)
	room.browserPolicy = BrowserAccess{Mode: BrowserWhitelist, Whitelist: DefaultBrowserWhitelist()}.policy()
	player := &Player{ID: 1, Name: "Alice"}
	for _, site := range []string{"https://LIVE.BILIBILI.COM:443/123", "https://v.qq.com/x", "http://www.iqiyi.com:80/", "https://v.youku.com/", "https://live.douyin.com/", "https://www.douyu.com/", "https://www.huya.com/"} {
		if _, err := sanitizeBrowserURL(site, room.browserPolicy); err != nil {
			t.Fatalf("%q: %v", site, err)
		}
	}
	const allowed = "https://live.bilibili.com/123"
	const external = "https://example.org/watch"
	navigate := func(address string) protocol.BrowserStateData {
		t.Helper()
		state, changed, err := room.ApplyBrowserControl(player, protocol.BrowserControlRequest{Action: protocol.BrowserActionNavigate, URL: address})
		if err != nil || !changed {
			t.Fatalf("navigate %q: %v", address, err)
		}
		return state
	}
	initial := navigate(allowed)
	for _, action := range []string{protocol.BrowserActionTakeControl, protocol.BrowserActionNavigate, protocol.BrowserActionPlay, protocol.BrowserActionPause, protocol.BrowserActionSeek, protocol.BrowserActionHeartbeat} {
		_, changed, err := room.ApplyBrowserControl(player, protocol.BrowserControlRequest{Action: action, URL: external})
		if err != errBrowserSiteDenied || changed || *room.BrowserStateSnapshot() != initial {
			t.Errorf("unexpected state after %s: %v", action, err)
		}
	}
	room.SetVisibility(protocol.RoomVisibilityPrivate, "123456")
	if room.SetVisibility(protocol.RoomVisibilityPublic, "") != nil || room.BrowserStateSnapshot().URL != allowed {
		t.Fatal("allowed URL should survive publication")
	}
	room.SetVisibility(protocol.RoomVisibilityPrivate, "123456")
	private := navigate(external)
	closed := room.SetVisibility(protocol.RoomVisibilityPublic, "")
	if closed == nil || closed.Active || closed.URL != "" || closed.Revision <= private.Revision || room.BrowserStateSnapshot() != nil {
		t.Fatal("private URL survived publication")
	}
}

func TestStandaloneBrowserPolicy(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	path := filepath.Join(t.TempDir(), "config.json")
	cfg.BrowserAccess = BrowserAccess{Mode: BrowserBlacklist, Blacklist: []string{"Example.org"}, Whitelist: []string{"*.example.org"}}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadOrCreateConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	check := func(s *Server, site string, deny bool) {
		t.Helper()
		room := s.rooms[protocol.LobbyRoomID]
		_, changed, err := room.ApplyBrowserControl(&Player{ID: 1}, protocol.BrowserControlRequest{Action: protocol.BrowserActionNavigate, URL: site})
		if deny && (err != errBrowserSiteDenied || changed) || !deny && (err != nil || !changed) {
			t.Fatalf("site %s, expected deny=%v, changed=%v, error=%v", site, deny, changed, err)
		}
	}
	const site = "https://media.example.org/watch"
	check(NewServer(cfg), site, false)
	standalone := NewStandaloneServer(cfg)
	check(standalone, site, true)
	check(standalone, "https://EXAMPLE.org.:8443/", true)
	check(standalone, "https://otherexample.org/", false)
	cfg.BrowserAccess.Mode = BrowserWhitelist
	standalone = NewStandaloneServer(cfg)
	check(standalone, site, false)
	check(standalone, "https://example.org/", true)
	check(standalone, "https://www.bilibili.com/", true)
	cfg.BrowserAccess.Whitelist = []string{}
	check(NewStandaloneServer(cfg), site, true)
	cfg.BrowserAccess.Mode = BrowserOff
	check(NewStandaloneServer(cfg), site, false)
	cfg.BrowserAccess.Blacklist = []string{"https://example.org/"}
	if SaveConfig(path, cfg) == nil {
		t.Fatal("accepted URL as hostname")
	}
}
