package mobile_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vrmlanserver/src/client/mobile"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

type testListener struct {
	connectedCh         chan protocol.WelcomeData
	disconnectedCh      chan string
	playerJoinCh        chan protocol.PlayerState
	playerLeaveCh       chan int64
	avatarUpdatedCh     chan protocol.AvatarUpdatedData
	seatUpdatedCh       chan protocol.SeatUpdatedData
	roomSwitchedCh      chan protocol.RoomSwitchedData
	roomLayoutUpdatedCh chan protocol.RoomLayoutUpdatedData
	roomWorldUpdatedCh  chan protocol.RoomWorldUpdatedData
	xrWorldSyncCh       chan protocol.XRWorldSyncData
	playerRoleUpdatedCh chan protocol.PlayerRoleUpdatedData
	chatCh              chan protocol.ChatBroadcastData
	playerStatusCh      chan protocol.PlayerStatusBroadcastData
	browserStateCh      chan protocol.BrowserStateData
	serverErrCh         chan string
}

func newTestListener() *testListener {
	return &testListener{
		connectedCh:         make(chan protocol.WelcomeData, 4),
		disconnectedCh:      make(chan string, 4),
		playerJoinCh:        make(chan protocol.PlayerState, 4),
		playerLeaveCh:       make(chan int64, 4),
		avatarUpdatedCh:     make(chan protocol.AvatarUpdatedData, 4),
		seatUpdatedCh:       make(chan protocol.SeatUpdatedData, 8),
		roomSwitchedCh:      make(chan protocol.RoomSwitchedData, 4),
		roomLayoutUpdatedCh: make(chan protocol.RoomLayoutUpdatedData, 4),
		roomWorldUpdatedCh:  make(chan protocol.RoomWorldUpdatedData, 8),
		xrWorldSyncCh:       make(chan protocol.XRWorldSyncData, 8),
		playerRoleUpdatedCh: make(chan protocol.PlayerRoleUpdatedData, 4),
		chatCh:              make(chan protocol.ChatBroadcastData, 8),
		playerStatusCh:      make(chan protocol.PlayerStatusBroadcastData, 8),
		browserStateCh:      make(chan protocol.BrowserStateData, 8),
		serverErrCh:         make(chan string, 4),
	}
}

func (l *testListener) OnConnected(welcomeJSON string) {
	var w protocol.WelcomeData
	if json.Unmarshal([]byte(welcomeJSON), &w) == nil {
		l.connectedCh <- w
	}
}

func (l *testListener) OnDisconnected(reason string) {
	l.disconnectedCh <- reason
}

func (l *testListener) OnPlayerJoin(playerJSON string) {
	var p protocol.PlayerState
	if json.Unmarshal([]byte(playerJSON), &p) == nil {
		l.playerJoinCh <- p
	}
}

func (l *testListener) OnPlayerLeave(playerID int64, _ string) {
	l.playerLeaveCh <- playerID
}

func (l *testListener) OnAvatarUpdated(eventJSON string) {
	var ev protocol.AvatarUpdatedData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.avatarUpdatedCh <- ev
	}
}

func (l *testListener) OnSeatUpdated(eventJSON string) {
	var ev protocol.SeatUpdatedData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.seatUpdatedCh <- ev
	}
}

func (l *testListener) OnRoomSwitched(eventJSON string) {
	var ev protocol.RoomSwitchedData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.roomSwitchedCh <- ev
	}
}

func (l *testListener) OnRoomLayoutUpdated(eventJSON string) {
	var ev protocol.RoomLayoutUpdatedData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.roomLayoutUpdatedCh <- ev
	}
}

func (l *testListener) OnRoomWorldUpdated(eventJSON string) {
	var ev protocol.RoomWorldUpdatedData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.roomWorldUpdatedCh <- ev
	}
}

func (l *testListener) OnXRWorldSync(syncJSON string) {
	var ev protocol.XRWorldSyncData
	if json.Unmarshal([]byte(syncJSON), &ev) == nil {
		l.xrWorldSyncCh <- ev
	}
}

func (l *testListener) OnPlayerRoleUpdated(eventJSON string) {
	var ev protocol.PlayerRoleUpdatedData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.playerRoleUpdatedCh <- ev
	}
}

func (l *testListener) OnChat(chatJSON string) {
	var ev protocol.ChatBroadcastData
	if json.Unmarshal([]byte(chatJSON), &ev) == nil {
		l.chatCh <- ev
	}
}

func (l *testListener) OnPlayerStatus(eventJSON string) {
	var ev protocol.PlayerStatusBroadcastData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.playerStatusCh <- ev
	}
}

func (l *testListener) OnBrowserState(stateJSON string) {
	var ev protocol.BrowserStateData
	if json.Unmarshal([]byte(stateJSON), &ev) == nil {
		l.browserStateCh <- ev
	}
}

func (l *testListener) OnServerError(code string, message string) {
	l.serverErrCh <- code + ":" + message
}

func TestMobileClientEndToEnd(t *testing.T) {
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = t.TempDir()
	cfg.EnableLANDiscovery = false
	cfg.RoomPassword = "pico-pw"

	srv := servercore.NewServer(cfg)
	gw := transport.NewServer(srv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer stopCancel()
		_ = gw.Stop(stopCtx)
	}()

	l1 := newTestListener()
	m1 := mobile.NewMobileClient()
	m1.SetListener(l1)
	if err := m1.SetCacheDir(""); err == nil {
		t.Fatal("expected empty cache dir error")
	}
	if err := m1.SetCacheDir(t.TempDir()); err != nil {
		t.Fatalf("m1 SetCacheDir: %v", err)
	}
	defer m1.Disconnect()

	l2 := newTestListener()
	m2 := mobile.NewMobileClient()
	m2.SetListener(l2)
	if err := m2.SetCacheDir(t.TempDir()); err != nil {
		t.Fatalf("m2 SetCacheDir: %v", err)
	}
	defer m2.Disconnect()

	healthJSON, err := m1.ProbeServerHealthJSON(gw.Addr(), 3000)
	if err != nil {
		t.Fatalf("ProbeServerHealthJSON: %v", err)
	}
	var probe struct {
		Health protocol.HealthResponse `json:"health"`
		RTTMs  int64                   `json:"rttMs"`
	}
	if err := json.Unmarshal([]byte(healthJSON), &probe); err != nil || probe.Health.Status != "ok" || !probe.Health.PasswordEnabled {
		t.Fatalf("unexpected health probe JSON %q err=%v", healthJSON, err)
	}

	welcome1JSON, err := m1.Connect(gw.Addr(), "", "PICO-A", "pico-pw", "", 0, 5000)
	if err != nil {
		t.Fatalf("m1 Connect: %v", err)
	}
	var welcome1 protocol.WelcomeData
	if err := json.Unmarshal([]byte(welcome1JSON), &welcome1); err != nil || !m1.IsConnected() || !m1.IsEncrypted() {
		t.Fatalf("unexpected m1 welcome: err=%v connected=%v encrypted=%v", err, m1.IsConnected(), m1.IsEncrypted())
	}

	select {
	case wEv := <-l1.connectedCh:
		if wEv.PlayerID != uint32(m1.PlayerID()) {
			t.Fatalf("listener connected PlayerID=%d, want %d", wEv.PlayerID, m1.PlayerID())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnConnected")
	}

	if _, err := m2.Connect(gw.Addr(), "", "PICO-B", "pico-pw", "", 0, 5000); err != nil {
		t.Fatalf("m2 Connect: %v", err)
	}
	m2ID := m2.PlayerID()

	select {
	case joined := <-l1.playerJoinCh:
		if joined.ClientType != protocol.ClientTypeXR || joined.Name != "PICO-B" {
			t.Fatalf("expected ClientTypeXR join for PICO-B, got %+v", joined)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnPlayerJoin")
	}

	roomJSON, err := m2.GetRoomInfoJSON()
	if err != nil || !bytes.Contains([]byte(roomJSON), []byte("Public Lobby")) {
		t.Fatalf("unexpected room info json=%q err=%v", roomJSON, err)
	}
	playersJSON, err := m2.GetPlayersJSON()
	if err != nil || !bytes.Contains([]byte(playersJSON), []byte("PICO-A")) {
		t.Fatalf("unexpected players json=%q err=%v", playersJSON, err)
	}

	// Poll initial welcome state and confirm subsequent unchanged poll returns nil
	initBuf, err := m2.PollRemoteStates(0)
	if err != nil || len(initBuf) == 0 {
		t.Fatalf("expected initial PollRemoteStates payload, len=%d err=%v", len(initBuf), err)
	}
	seq, _, err := protocol.DecodeRemoteStatesSnapshot(initBuf)
	if err != nil {
		t.Fatalf("decode initial remote states: %v", err)
	}
	if unchanged, err := m2.PollRemoteStates(int64(seq)); err != nil || unchanged != nil {
		t.Fatalf("expected nil on unchanged poll, len=%d err=%v", len(unchanged), err)
	}

	// Send transform + compact right-handed pose from m1 -> poll from m2
	if err := m1.SendTransform(2.5, 0.0, -1.5, 0, 0, 0, 1); err != nil {
		t.Fatalf("m1 SendTransform: %v", err)
	}
	wantPose := protocol.HumanoidPoseFrame{
		TimestampMs: 1764258000999,
		Bones: []protocol.HumanoidBonePose{
			{Bone: protocol.BoneHips, HasPos: true, Pos: [3]float32{0.1, 0.95, 0.2}, Rot: [4]float32{0, 0, 0, 1}},
			{Bone: protocol.BoneRightUpperArm, Rot: [4]float32{0, 0, 0.5, 0.8660254}},
		},
	}
	if err := m1.SendPoseCompact(protocol.EncodeCompactPoseFrame(wantPose)); err != nil {
		t.Fatalf("m1 SendPoseCompact: %v", err)
	}

	var gotTF, gotPose bool
	curSeq := int64(seq)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		buf, err := m2.PollRemoteStates(curSeq)
		if err != nil {
			t.Fatalf("PollRemoteStates: %v", err)
		}
		if buf == nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		nextSeq, states, err := protocol.DecodeRemoteStatesSnapshot(buf)
		if err != nil || len(states) != 1 {
			t.Fatalf("DecodeRemoteStatesSnapshot failed: err=%v len=%d", err, len(states))
		}
		curSeq = int64(nextSeq)
		st := states[0]
		if st.HasTransform && st.Transform.Pos == [3]float32{2.5, 0.0, -1.5} {
			gotTF = true
		}
		if st.HasPose && len(st.Pose.Bones) == 2 &&
			st.Pose.Bones[1].Bone == protocol.BoneRightUpperArm &&
			math.Abs(float64(st.Pose.Bones[1].Rot[2]-0.5)) < 1e-5 {
			gotPose = true
		}
		if gotTF && gotPose {
			break
		}
	}
	if !gotTF || !gotPose {
		t.Fatalf("missing transform/pose over MobileClient: gotTF=%v gotPose=%v", gotTF, gotPose)
	}

	// File upload + EnsurePlainAvatarFile round-trip
	blobData := bytes.Repeat([]byte("MOBILE-BLOB-PAYLOAD-"), 128)
	blobPath := filepath.Join(t.TempDir(), "test.vrm")
	if err := os.WriteFile(blobPath, blobData, 0o644); err != nil {
		t.Fatalf("write test blob: %v", err)
	}
	hash, err := m1.UploadAvatarFile(blobPath, "", 5000)
	if err != nil || hash == "" {
		t.Fatalf("UploadAvatarFile: hash=%q err=%v", hash, err)
	}

	var avEv protocol.AvatarUpdatedData
	select {
	case avEv = <-l2.avatarUpdatedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 OnAvatarUpdated")
	}

	localPlainPath, err := m2.EnsurePlainAvatarFile(avEv.AvatarHash, avEv.Encrypted, avEv.IV, 5000)
	if err != nil {
		t.Fatalf("EnsurePlainAvatarFile: %v", err)
	}
	gotBlob, err := os.ReadFile(localPlainPath)
	if err != nil || !bytes.Equal(gotBlob, blobData) {
		t.Fatalf("EnsurePlainAvatarFile content mismatch: err=%v len=%d", err, len(gotBlob))
	}

	// Seat selection round-trip
	if err := m1.SelectSeat(3); err != nil {
		t.Fatalf("m1 SelectSeat(3): %v", err)
	}
	for _, pair := range []struct {
		name string
		ch   <-chan protocol.SeatUpdatedData
	}{
		{"m1", l1.seatUpdatedCh},
		{"m2", l2.seatUpdatedCh},
	} {
		select {
		case seatEv := <-pair.ch:
			if seatEv.SeatIndex != 3 {
				t.Fatalf("%s expected SeatIndex=3, got %d", pair.name, seatEv.SeatIndex)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s OnSeatUpdated", pair.name)
		}
	}
	if m1.SeatIndex() != 3 {
		t.Fatalf("expected m1.SeatIndex()=3, got %d", m1.SeatIndex())
	}

	// Admin promotion -> XR takeover -> XR mesh sync -> reset_origin round-trip
	if m1.IsAdmin() {
		t.Fatal("expected m1 not admin initially")
	}
	if !srv.SetAdmin(m1.PlayerUUID(), true) {
		t.Fatal("SetAdmin failed")
	}
	select {
	case roleEv := <-l1.playerRoleUpdatedCh:
		if !roleEv.IsAdmin || roleEv.PlayerID != uint32(m1.PlayerID()) {
			t.Fatalf("unexpected OnPlayerRoleUpdated: %+v", roleEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnPlayerRoleUpdated")
	}
	if !m1.IsAdmin() {
		t.Fatal("expected m1.IsAdmin()=true after promotion")
	}

	if err := m1.UpdateRoomWorld(protocol.RoomWorldActionTakeover, int(protocol.WorldTypeXR)); err != nil {
		t.Fatalf("m1 UpdateRoomWorld(takeover): %v", err)
	}
	select {
	case worldEv := <-l2.roomWorldUpdatedCh:
		if worldEv.WorldType != protocol.WorldTypeXR || worldEv.WorldOwnerPlayerID != uint32(m1.PlayerID()) {
			t.Fatalf("unexpected m2 OnRoomWorldUpdated after takeover: %+v", worldEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 OnRoomWorldUpdated after takeover")
	}
	// Drain m1's takeover echo
	select {
	case <-l1.roomWorldUpdatedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnRoomWorldUpdated after takeover")
	}

	floorPayload, err := protocol.EncodeXRMeshPayload(
		[]int16{0, 0, 0, 1000, 0, 0, 0, 0, 1000},
		[]uint16{0, 1, 2},
		[]uint8{protocol.XRSemanticID("FLOOR"), protocol.XRSemanticID("FLOOR"), protocol.XRSemanticID("FLOOR")},
	)
	if err != nil {
		t.Fatalf("encode mesh: %v", err)
	}
	syncJSON, _ := json.Marshal(protocol.XRWorldSyncData{
		RoomID:   0,
		Revision: 1,
		Reset:    true,
		MeshUpserts: []protocol.XRMeshChunkData{
			{ID: "xr-floor", Bounds: [3]float32{3.0, 0.1, 2.5}, PayloadB64: floorPayload},
		},
	})
	if err := m1.SendXRWorldSyncJSON(string(syncJSON)); err != nil {
		t.Fatalf("m1 SendXRWorldSyncJSON: %v", err)
	}

	// Subscribe m2 to verify initial snapshot replay + live delta reception + unsubscribe
	if err := m2.SetWorldSubscribed(true); err != nil {
		t.Fatalf("m2 SetWorldSubscribed(true): %v", err)
	}
	select {
	case snapEv := <-l2.xrWorldSyncCh:
		if !snapEv.Reset || len(snapEv.MeshUpserts) != 1 || snapEv.MeshUpserts[0].ID != "xr-floor" {
			t.Fatalf("unexpected m2 initial XRWorldSync replay: %+v", snapEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 initial OnXRWorldSync replay")
	}

	wallJSON, _ := json.Marshal(protocol.XRWorldSyncData{
		RoomID:   0,
		Revision: 2,
		Reset:    false,
		MeshUpserts: []protocol.XRMeshChunkData{
			{ID: "xr-wall", Bounds: [3]float32{2.0, 2.0, 0.1}, PayloadB64: floorPayload},
		},
	})
	if err := m1.SendXRWorldSyncJSON(string(wallJSON)); err != nil {
		t.Fatalf("m1 delta SendXRWorldSyncJSON: %v", err)
	}
	select {
	case deltaEv := <-l2.xrWorldSyncCh:
		if deltaEv.Reset || deltaEv.Revision != 2 || len(deltaEv.MeshUpserts) != 1 || deltaEv.MeshUpserts[0].ID != "xr-wall" {
			t.Fatalf("unexpected m2 delta OnXRWorldSync: %+v", deltaEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 delta OnXRWorldSync")
	}

	if err := m2.SetWorldSubscribed(false); err != nil {
		t.Fatalf("m2 SetWorldSubscribed(false): %v", err)
	}
	// Give the server a brief moment to process world_subscribe(false) before uploading rev 3
	time.Sleep(50 * time.Millisecond)
	unsubJSON, _ := json.Marshal(protocol.XRWorldSyncData{
		RoomID:      0,
		Revision:    3,
		Reset:       false,
		MeshRemoved: []string{"xr-wall"},
	})
	if err := m1.SendXRWorldSyncJSON(string(unsubJSON)); err != nil {
		t.Fatalf("m1 unsub SendXRWorldSyncJSON: %v", err)
	}
	select {
	case extra := <-l2.xrWorldSyncCh:
		t.Fatalf("expected no OnXRWorldSync after unsubscribe, got %+v", extra)
	case <-time.After(200 * time.Millisecond):
	}

	if err := m1.UpdateRoomWorld(protocol.RoomWorldActionResetOrigin, int(protocol.WorldTypeXR)); err != nil {
		t.Fatalf("m1 UpdateRoomWorld(reset_origin): %v", err)
	}
	select {
	case resetEv := <-l1.roomWorldUpdatedCh:
		if len(resetEv.Seats) == 0 {
			t.Fatalf("expected seats in reset_origin event, got %+v", resetEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnRoomWorldUpdated after reset_origin")
	}

	m2.Disconnect()
	select {
	case pid := <-l1.playerLeaveCh:
		if pid != m2ID {
			t.Fatalf("expected OnPlayerLeave for m2 id=%d, got %d", m2ID, pid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnPlayerLeave")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = gw.Stop(stopCtx)
	stopCancel()
	select {
	case <-l1.disconnectedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnDisconnected on server shutdown")
	}
}

func TestMobileEmbeddedServerChatVoiceAndRooms(t *testing.T) {
	hostUUID := "11111111-2222-4333-8444-555555555555"
	emb := mobile.NewEmbeddedServer()
	logCh := make(chan string, 16)
	emb.SetEventListener(&testEmbeddedServerListener{logCh: logCh})

	if err := emb.StartWithHost(
		"PICO-Host",
		"127.0.0.1:0",
		t.TempDir(),
		"pw",
		hostUUID,
		7,
		int(protocol.RoomLayoutRound),
		int(protocol.WorldTypeXR),
	); err != nil {
		t.Fatalf("EmbeddedServer StartWithHost: %v", err)
	}
	defer func() { _ = emb.Stop() }()

	if !emb.IsRunning() || emb.BoundAddr() == "" || emb.LocalIPv4() == "" {
		t.Fatalf("unexpected embedded server state: running=%v bound=%q local=%q", emb.IsRunning(), emb.BoundAddr(), emb.LocalIPv4())
	}

	l1 := newTestListener()
	m1 := mobile.NewMobileClient()
	m1.SetListener(l1)
	if err := m1.SetCacheDir(t.TempDir()); err != nil {
		t.Fatalf("m1 SetCacheDir: %v", err)
	}
	defer m1.Disconnect()

	l2 := newTestListener()
	m2 := mobile.NewMobileClient()
	m2.SetListener(l2)
	if err := m2.SetCacheDir(t.TempDir()); err != nil {
		t.Fatalf("m2 SetCacheDir: %v", err)
	}
	defer m2.Disconnect()

	w1JSON, err := m1.Connect(emb.BoundAddr(), hostUUID, "HostPICO", "pw", "", 0, 5000)
	if err != nil {
		t.Fatalf("m1 Connect: %v", err)
	}
	var w1 protocol.WelcomeData
	if err := json.Unmarshal([]byte(w1JSON), &w1); err != nil {
		t.Fatalf("unmarshal w1: %v", err)
	}
	if !m1.IsAdmin() || w1.Room.WorldType != protocol.WorldTypeXR {
		t.Fatalf("expected host auto-admin and WorldTypeXR lobby, got isAdmin=%v worldType=%v", m1.IsAdmin(), w1.Room.WorldType)
	}

	if _, err := m2.Connect(emb.BoundAddr(), "", "PeerPICO", "pw", "", 0, 5000); err != nil {
		t.Fatalf("m2 Connect: %v", err)
	}
	if m2.IsAdmin() {
		t.Fatal("expected peer not admin initially")
	}

	// Chat round-trip
	if err := m1.SendChat("你好 PICO"); err != nil {
		t.Fatalf("SendChat: %v", err)
	}
	for _, pair := range []struct {
		name string
		ch   <-chan protocol.ChatBroadcastData
	}{
		{"m1", l1.chatCh},
		{"m2", l2.chatCh},
	} {
		select {
		case msg := <-pair.ch:
			if msg.Text != "你好 PICO" || msg.Name != "HostPICO" {
				t.Fatalf("%s unexpected chat: %+v", pair.name, msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s OnChat", pair.name)
		}
	}

	// Voice PCM16 round-trip + Little-Endian PollVoiceFrames decoding
	pcm640 := make([]byte, 640)
	for i := range 320 {
		sample := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/16000))
		binary.LittleEndian.PutUint16(pcm640[i*2:], uint16(sample))
	}
	if err := m1.SendVoicePCM16(pcm640); err != nil {
		t.Fatalf("SendVoicePCM16: %v", err)
	}
	var polled []byte
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		buf, err := m2.PollVoiceFrames(16)
		if err != nil {
			t.Fatalf("PollVoiceFrames: %v", err)
		}
		if len(buf) > 0 {
			polled = buf
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(polled) != 2+12+640 {
		t.Fatalf("expected compact voice packet len=%d, got %d", 2+12+640, len(polled))
	}
	count := binary.LittleEndian.Uint16(polled[0:2])
	pid := binary.LittleEndian.Uint32(polled[2:6])
	flags := binary.LittleEndian.Uint16(polled[10:12])
	dlen := binary.LittleEndian.Uint16(polled[12:14])
	if count != 1 || pid != uint32(m1.PlayerID()) || flags != protocol.FlagVoicePCM16 || dlen != 640 {
		t.Fatalf("unexpected voice frame header/payload: count=%d pid=%d flags=%d len=%d", count, pid, flags, dlen)
	}
	// Opus has lookahead and is lossy. Check for the transmitted tone in
	// the second half of the decoded PCM frame regardless of phase.
	var sine, cosine float64
	for i := 160; i < 320; i++ {
		sample := float64(int16(binary.LittleEndian.Uint16(polled[14+i*2:])))
		angle := 2 * math.Pi * 440 * float64(i) / 16000
		sine += sample * math.Sin(angle)
		cosine += sample * math.Cos(angle)
	}
	if math.Hypot(sine, cosine)/80 < 1000 {
		t.Fatal("missing 440 Hz voice signal")
	}
	if empty, err := m2.PollVoiceFrames(16); err != nil || empty != nil {
		t.Fatalf("expected empty queue on second PollVoiceFrames, len=%d err=%v", len(empty), err)
	}

	// Layout update + custom round radius + Role promotion + Room creation + FetchRooms + SwitchRoom
	if err := m1.UpdateRoomLayoutWithRadius(int(protocol.RoomLayoutRound), 2.2); err != nil {
		t.Fatalf("UpdateRoomLayoutWithRadius: %v", err)
	}
	select {
	case layEv := <-l2.roomLayoutUpdatedCh:
		if layEv.LayoutType != protocol.RoomLayoutRound || math.Abs(float64(layEv.RoundRadius)-2.2) > 1e-4 {
			t.Fatalf("expected Round layout with radius 2.2, got %+v", layEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 OnRoomLayoutUpdated (custom radius)")
	}

	if err := m1.UpdateRoomLayout(int(protocol.RoomLayoutSideBySide)); err != nil {
		t.Fatalf("UpdateRoomLayout: %v", err)
	}
	select {
	case layEv := <-l2.roomLayoutUpdatedCh:
		if layEv.LayoutType != protocol.RoomLayoutSideBySide {
			t.Fatalf("expected SideBySide layout, got %v", layEv.LayoutType)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 OnRoomLayoutUpdated")
	}

	if err := m1.UpdatePlayerRole(m2.PlayerID(), "", true); err != nil {
		t.Fatalf("UpdatePlayerRole: %v", err)
	}
	select {
	case roleEv := <-l2.playerRoleUpdatedCh:
		if !roleEv.IsAdmin || roleEv.PlayerID != uint32(m2.PlayerID()) {
			t.Fatalf("unexpected OnPlayerRoleUpdated for m2: %+v", roleEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 OnPlayerRoleUpdated")
	}
	if !m2.IsAdmin() {
		t.Fatal("expected m2.IsAdmin() == true after UpdatePlayerRole")
	}

	if err := m2.CreateRoom("XR Room", 7, int(protocol.RoomLayoutRound), int(protocol.WorldTypeXR)); err != nil {
		t.Fatalf("m2 CreateRoom: %v", err)
	}
	var sw2 protocol.RoomSwitchedData
	select {
	case sw2 = <-l2.roomSwitchedCh:
		if sw2.Room.Name != "XR Room" || sw2.Room.WorldType != protocol.WorldTypeXR || sw2.Room.RoomID == 0 {
			t.Fatalf("unexpected sw2: %+v", sw2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m2 OnRoomSwitched after CreateRoom")
	}

	roomsJSON, err := m1.FetchRoomsJSON(3000)
	if err != nil || !bytes.Contains([]byte(roomsJSON), []byte("XR Room")) {
		t.Fatalf("expected XR Room in FetchRoomsJSON, got %q err=%v", roomsJSON, err)
	}
	if err := m1.SwitchRoom(int(sw2.Room.RoomID)); err != nil {
		t.Fatalf("m1 SwitchRoom: %v", err)
	}
	select {
	case sw1 := <-l1.roomSwitchedCh:
		if sw1.Room.RoomID != sw2.Room.RoomID {
			t.Fatalf("expected m1 switched to room %d, got %d", sw2.Room.RoomID, sw1.Room.RoomID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnRoomSwitched")
	}

	statusJSON, err := emb.GetStatusJSON()
	if err != nil || !bytes.Contains([]byte(statusJSON), []byte("XR Room")) {
		t.Fatalf("unexpected GetStatusJSON: %q err=%v", statusJSON, err)
	}

	if err := emb.Stop(); err != nil {
		t.Fatalf("EmbeddedServer Stop: %v", err)
	}
	select {
	case <-l1.disconnectedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnDisconnected on embedded stop")
	}
}

type testEmbeddedServerListener struct {
	logCh chan string
}

func (l *testEmbeddedServerListener) OnLog(level string, category string, message string) {
	select {
	case l.logCh <- level + ":" + category + ":" + message:
	default:
	}
}
