package mobile_test

import (
	"bytes"
	"context"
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
	playerRoleUpdatedCh chan protocol.PlayerRoleUpdatedData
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
		playerRoleUpdatedCh: make(chan protocol.PlayerRoleUpdatedData, 4),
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

func (l *testListener) OnPlayerRoleUpdated(eventJSON string) {
	var ev protocol.PlayerRoleUpdatedData
	if json.Unmarshal([]byte(eventJSON), &ev) == nil {
		l.playerRoleUpdatedCh <- ev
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
