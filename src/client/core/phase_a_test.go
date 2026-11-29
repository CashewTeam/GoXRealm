package core_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func startTestServer(t *testing.T, password string) (*servercore.Server, *transport.Server) {
	t.Helper()
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = t.TempDir()
	cfg.EnableLANDiscovery = false
	cfg.RoomPassword = password
	srv := servercore.NewServer(cfg)
	gw := transport.NewServer(srv)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer stopCancel()
		_ = gw.Stop(stopCtx)
	})
	return srv, gw
}

func TestSendPoseCompactAndPollRemoteStates(t *testing.T) {
	_, gw := startTestServer(t, "xr-secret")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	c1, err := clientcore.NewClientWithCacheDir(clientcore.Callbacks{}, t.TempDir())
	if err != nil {
		t.Fatalf("NewClientWithCacheDir c1: %v", err)
	}
	defer c1.Disconnect()

	leftCh := make(chan protocol.PlayerLeaveData, 2)
	c2, err := clientcore.NewClientWithCacheDir(clientcore.Callbacks{
		OnPlayerLeave: func(ev protocol.PlayerLeaveData) { leftCh <- ev },
	}, t.TempDir())
	if err != nil {
		t.Fatalf("NewClientWithCacheDir c2: %v", err)
	}
	defer c2.Disconnect()

	w1, err := c1.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "XR-Alice",
		ClientType: protocol.ClientTypeXR,
		Password:   "xr-secret",
	})
	if err != nil {
		t.Fatalf("c1 connect: %v", err)
	}

	if _, err := c2.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "XR-Bob",
		ClientType: protocol.ClientTypeXR,
		Password:   "xr-secret",
	}); err != nil {
		t.Fatalf("c2 connect: %v", err)
	}

	ver, snaps := c2.PollRemoteSnapshots(0)
	if len(snaps) != 1 || snaps[0].PlayerID != w1.PlayerID || !snaps[0].HasTransform {
		t.Fatalf("expected initial c1 snapshot on welcome, got ver=%d snaps=%+v", ver, snaps)
	}
	if verUnchanged, compactNil := c2.PollRemoteStatesCompact(ver); compactNil != nil || verUnchanged != ver {
		t.Fatalf("expected nil compact poll when unchanged, got ver=%d len=%d", verUnchanged, len(compactNil))
	}

	wantTF := protocol.Transform{
		Pos: [3]float32{1.25, 0.0, -2.5},
		Rot: [4]float32{0, 0.7071068, 0, 0.7071068},
	}
	wantPose := protocol.HumanoidPoseFrame{
		TimestampMs: 1764258000555,
		Bones: []protocol.HumanoidBonePose{
			{Bone: protocol.BoneHips, HasPos: true, Pos: [3]float32{0.15, 0.92, -0.05}, Rot: [4]float32{0, 0, 0, 1}},
			{Bone: protocol.BoneLeftUpperArm, Rot: [4]float32{0, 0, -0.5, 0.8660254}},
			{Bone: protocol.BoneLeftThumbMetacarpal, Rot: [4]float32{0, -0.1, 0, 0.9949874}},
		},
		Blends: []protocol.HumanoidBlendValue{
			{Preset: protocol.BlendAa, Value: 0.35},
		},
		ApplyBlend: true,
	}

	if err := c1.SendTransform(wantTF); err != nil {
		t.Fatalf("c1 SendTransform: %v", err)
	}
	if err := c1.SendPoseCompact(protocol.EncodeCompactPoseFrame(wantPose)); err != nil {
		t.Fatalf("c1 SendPoseCompact: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var latestVer = ver
	var gotCompact []byte
	var gotPose, gotTF bool
	for time.Now().Before(deadline) {
		nextVer, compact := c2.PollRemoteStatesCompact(latestVer)
		if compact != nil {
			latestVer = nextVer
			gotCompact = compact
			decVer, decStates, err := protocol.DecodeRemoteStatesSnapshot(compact)
			if err != nil {
				t.Fatalf("DecodeRemoteStatesSnapshot: %v", err)
			}
			if decVer != nextVer || len(decStates) != 1 {
				t.Fatalf("unexpected decoded snapshot header: ver=%d len=%d", decVer, len(decStates))
			}
			st := decStates[0]
			if st.HasTransform && st.Transform.Pos == wantTF.Pos {
				gotTF = true
			}
			if st.HasPose && len(st.Pose.Bones) == 3 {
				if st.Pose.Bones[1].Bone == protocol.BoneLeftUpperArm &&
					math.Abs(float64(st.Pose.Bones[1].Rot[2]-wantPose.Bones[1].Rot[2])) < 1e-5 &&
					st.Pose.Bones[2].Bone == protocol.BoneLeftThumbMetacarpal &&
					math.Abs(float64(st.Pose.Bones[0].Pos[0]-wantPose.Bones[0].Pos[0])) < 1e-5 {
					gotPose = true
				}
			}
			if gotTF && gotPose {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !gotTF || !gotPose || len(gotCompact) == 0 {
		t.Fatalf("did not receive expected transform & right-handed pose (gotTF=%v gotPose=%v)", gotTF, gotPose)
	}

	// Disconnecting c1 should remove c1 from c2's remote state cache.
	c1.Disconnect()
	select {
	case ev := <-leftCh:
		if ev.PlayerID != w1.PlayerID {
			t.Fatalf("unexpected player_leave: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for c1 player_leave")
	}
	_, afterLeave := c2.PollRemoteSnapshots(0)
	if len(afterLeave) != 0 {
		t.Fatalf("expected remote snapshots empty after c1 leave, got %+v", afterLeave)
	}
}

func TestAsyncConflationAndThrottle(t *testing.T) {
	_, gw := startTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	c1, err := clientcore.NewClientWithCacheDir(clientcore.Callbacks{}, t.TempDir())
	if err != nil {
		t.Fatalf("new c1: %v", err)
	}
	defer c1.Disconnect()
	c1.SetRealtimeSendInterval(40 * time.Millisecond)

	var mu sync.Mutex
	var received []float32
	c2, err := clientcore.NewClientWithCacheDir(clientcore.Callbacks{
		OnBinaryFrame: func(hdr protocol.BinaryHeader, _ []byte, payload []byte) {
			if hdr.MsgType != protocol.MsgTransform {
				return
			}
			if tf, err := protocol.DecodeTransformPayload(payload); err == nil {
				mu.Lock()
				received = append(received, tf.Pos[0])
				mu.Unlock()
			}
		},
	}, t.TempDir())
	if err != nil {
		t.Fatalf("new c2: %v", err)
	}
	defer c2.Disconnect()

	if _, err := c1.Connect(ctx, clientcore.ConnectOptions{ServerAddr: gw.Addr(), Name: "BurstA", ClientType: protocol.ClientTypeXR}); err != nil {
		t.Fatalf("c1 connect: %v", err)
	}
	if _, err := c2.Connect(ctx, clientcore.ConnectOptions{ServerAddr: gw.Addr(), Name: "BurstB", ClientType: protocol.ClientTypeXR}); err != nil {
		t.Fatalf("c2 connect: %v", err)
	}

	start := time.Now()
	for i := 0; i < 50; i++ {
		if err := c1.SendTransform(protocol.Transform{
			Pos: [3]float32{float32(i), 0, 0},
			Rot: [4]float32{0, 0, 0, 1},
		}); err != nil {
			t.Fatalf("SendTransform(%d): %v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Fatalf("50 SendTransform calls took %v, expected non-blocking enqueue", elapsed)
	}

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(received)
		var last float32 = -1
		if n > 0 {
			last = received[n-1]
		}
		mu.Unlock()
		if n > 0 && last == 49 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) == 0 || len(received) >= 10 {
		t.Fatalf("expected conflated burst (1..9 frames), got %d frames: %v", len(received), received)
	}
	if received[len(received)-1] != 49 {
		t.Fatalf("expected final conflated frame pos.x=49, got %v (all=%v)", received[len(received)-1], received)
	}
}

func TestFileBasedAvatarAndLazyCache(t *testing.T) {
	if _, err := clientcore.NewClientWithCacheDir(clientcore.Callbacks{}, ""); err == nil {
		t.Fatal("expected empty cache dir to fail")
	}

	lazy := clientcore.NewClientLazyCache(clientcore.Callbacks{})
	if lazy.AvatarCache() != nil {
		t.Fatal("expected lazy client to start with nil AvatarCache")
	}
	if _, _, err := lazy.EnsurePlainAvatarFile(context.Background(), "00", false, ""); err == nil {
		t.Fatal("expected EnsurePlainAvatarFile without cache dir to fail")
	}

	_, gw := startTestServer(t, "file-pw")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	c1, err := clientcore.NewClientWithCacheDir(clientcore.Callbacks{}, t.TempDir())
	if err != nil {
		t.Fatalf("new c1: %v", err)
	}
	defer c1.Disconnect()

	avatarCh := make(chan protocol.AvatarUpdatedData, 2)
	c2 := clientcore.NewClientLazyCache(clientcore.Callbacks{
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) { avatarCh <- ev },
	})
	if err := c2.SetAvatarCacheDir(t.TempDir()); err != nil {
		t.Fatalf("c2 SetAvatarCacheDir: %v", err)
	}
	defer c2.Disconnect()

	if _, err := c1.Connect(ctx, clientcore.ConnectOptions{ServerAddr: gw.Addr(), Name: "FileA", ClientType: protocol.ClientTypeXR, Password: "file-pw"}); err != nil {
		t.Fatalf("c1 connect: %v", err)
	}
	if _, err := c2.Connect(ctx, clientcore.ConnectOptions{ServerAddr: gw.Addr(), Name: "FileB", ClientType: protocol.ClientTypeXR, Password: "file-pw"}); err != nil {
		t.Fatalf("c2 connect: %v", err)
	}

	wantBytes := bytes.Repeat([]byte("MIRARU-BLOB-TEST-"), 256)
	srcPath := filepath.Join(t.TempDir(), "sample_avatar.vrm")
	if err := os.WriteFile(srcPath, wantBytes, 0o644); err != nil {
		t.Fatalf("write sample vrm: %v", err)
	}

	hash, uploaded, err := c1.UploadAndAnnounceAvatarFromFile(ctx, srcPath, "")
	if err != nil || !uploaded || hash == "" {
		t.Fatalf("UploadAndAnnounceAvatarFromFile failed: hash=%q uploaded=%v err=%v", hash, uploaded, err)
	}

	var avEv protocol.AvatarUpdatedData
	select {
	case avEv = <-avatarCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for avatar_updated")
	}

	plainPath, hit1, err := c2.EnsurePlainAvatarFile(ctx, avEv.AvatarHash, avEv.Encrypted, avEv.IV)
	if err != nil || hit1 {
		t.Fatalf("first EnsurePlainAvatarFile failed: path=%q hit=%v err=%v", plainPath, hit1, err)
	}
	gotBytes, err := os.ReadFile(plainPath)
	if err != nil || !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("decrypted file content mismatch: err=%v len=%d want=%d", err, len(gotBytes), len(wantBytes))
	}

	plainPath2, hit2, err := c2.EnsurePlainAvatarFile(ctx, avEv.AvatarHash, avEv.Encrypted, avEv.IV)
	if err != nil || !hit2 || plainPath2 != plainPath {
		t.Fatalf("second EnsurePlainAvatarFile expected cacheHit=true: path=%q hit=%v err=%v", plainPath2, hit2, err)
	}
}

func TestProbeServerHealth(t *testing.T) {
	_, gw := startTestServer(t, "pw-123")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	health, rttMs, err := clientcore.ProbeServerHealth(ctx, gw.Addr())
	if err != nil {
		t.Fatalf("ProbeServerHealth: %v", err)
	}
	if health.Status != "ok" || !health.PasswordEnabled || health.OnlinePlayers != 0 || rttMs < 0 {
		t.Fatalf("unexpected health response: %+v rtt=%d", health, rttMs)
	}

	if _, _, err := clientcore.ProbeServerHealth(ctx, ""); err == nil {
		t.Fatal("expected empty server addr to fail")
	}
}

func TestHeartbeatTimeoutDisconnectsSilentServer(t *testing.T) {
	silentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()

		// Read hello and send unencrypted welcome, then intentionally stop responding.
		_, _, err = conn.Read(r.Context())
		if err != nil {
			return
		}
		welcome, _ := protocol.MarshalEnvelope(protocol.TypeWelcome, 1, protocol.WelcomeData{
			PlayerID: 1,
			UUID:     protocol.NewUUIDv4(),
			Room:     protocol.RoomInfo{RoomID: 0, Name: protocol.LobbyRoomName},
		})
		if err := conn.Write(r.Context(), websocket.MessageText, welcome); err != nil {
			return
		}
		<-r.Context().Done()
	}))
	defer silentSrv.Close()

	discCh := make(chan error, 1)
	c := clientcore.NewClientLazyCache(clientcore.Callbacks{
		OnDisconnected: func(err error) { discCh <- err },
	})
	c.SetHeartbeatTimeout(220 * time.Millisecond)
	defer c.Disconnect()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: silentSrv.URL,
		Name:       "SilentTest",
		ClientType: protocol.ClientTypeXR,
	}); err != nil {
		t.Fatalf("connect to silent server: %v", err)
	}

	select {
	case err := <-discCh:
		if !errors.Is(err, clientcore.ErrHeartbeatTimeout) {
			t.Fatalf("expected ErrHeartbeatTimeout, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for heartbeat timeout disconnect")
	}
}
