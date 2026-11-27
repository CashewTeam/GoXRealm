package core_test

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func TestEndToEndTwoClientsInLobby(t *testing.T) {
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = t.TempDir()
	srvCore := servercore.NewServer(cfg)
	gw := transport.NewServer(srvCore)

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

	joinCh := make(chan protocol.PlayerState, 2)
	leaveCh := make(chan protocol.PlayerLeaveData, 2)
	tfCh := make(chan protocol.Transform, 2)
	vmcCh := make(chan []byte, 2)
	voiceCh := make(chan []byte, 2)
	avatarCh := make(chan protocol.AvatarUpdatedData, 2)
	chatCh := make(chan protocol.ChatBroadcastData, 2)

	c1 := clientcore.NewClient(clientcore.Callbacks{
		OnPlayerJoin:  func(p protocol.PlayerState) { joinCh <- p },
		OnPlayerLeave: func(ev protocol.PlayerLeaveData) { leaveCh <- ev },
		OnChat:        func(msg protocol.ChatBroadcastData) { chatCh <- msg },
	})
	_ = c1.SetAvatarCacheDir(t.TempDir())
	defer c1.Disconnect()

	w1, err := c1.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "Alice",
		ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil {
		t.Fatalf("c1 connect: %v", err)
	}

	c2 := clientcore.NewClient(clientcore.Callbacks{
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) { avatarCh <- ev },
		OnBinaryFrame: func(hdr protocol.BinaryHeader, _ []byte, payload []byte) {
			switch hdr.MsgType {
			case protocol.MsgTransform:
				if tf, err := protocol.DecodeTransformPayload(payload); err == nil {
					tfCh <- tf
				}
			case protocol.MsgVMCOSC:
				vmcCh <- append([]byte(nil), payload...)
			case protocol.MsgVoice:
				voiceCh <- append([]byte(nil), payload...)
			}
		},
	})
	_ = c2.SetAvatarCacheDir(t.TempDir())
	defer c2.Disconnect()

	w2, err := c2.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "Bob",
		ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil {
		t.Fatalf("c2 connect: %v", err)
	}
	if len(w2.Players) != 1 || w2.Players[0].PlayerID != w1.PlayerID {
		t.Fatalf("c2 expected Alice in welcome snapshot, got %+v", w2.Players)
	}

	select {
	case joined := <-joinCh:
		if joined.PlayerID != w2.PlayerID || joined.Name != "Bob" {
			t.Fatalf("unexpected join event: %+v", joined)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Bob player_join")
	}

	// Transform relay
	wantTF := protocol.Transform{Pos: [3]float32{3.5, 0.5, -4.0}, Rot: [4]float32{0, 1, 0, 0}}
	if err := c1.SendTransform(wantTF); err != nil {
		t.Fatalf("c1 send transform: %v", err)
	}
	select {
	case gotTF := <-tfCh:
		if gotTF.Pos != wantTF.Pos {
			t.Fatalf("transform mismatch: got %+v, want %+v", gotTF, wantTF)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for transform relay")
	}

	// VRM upload -> dedup hit -> avatar_updated broadcast -> c2 download & local cache hit
	fakeVRM := bytes.Repeat([]byte("glTF-VRM-TEST-PAYLOAD"), 256)
	hash, uploaded, err := c1.UploadAndAnnounceAvatar(ctx, fakeVRM, "test.vrm")
	if err != nil || !uploaded {
		t.Fatalf("first upload failed: uploaded=%v err=%v", uploaded, err)
	}
	hash2, uploaded2, err := c1.UploadAndAnnounceAvatar(ctx, fakeVRM, "test.vrm")
	if err != nil || uploaded2 || hash2 != hash {
		t.Fatalf("expected second upload to hit server cache: uploaded=%v hashMatch=%v err=%v", uploaded2, hash2 == hash, err)
	}

	select {
	case ev := <-avatarCh:
		if ev.PlayerID != w1.PlayerID || ev.AvatarHash != hash {
			t.Fatalf("unexpected avatar_updated: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for avatar_updated")
	}

	dlPath, cacheHit, err := c2.GetAvatarFilePath(ctx, hash)
	if err != nil || cacheHit {
		t.Fatalf("c2 first download expected cacheHit=false: hit=%v err=%v", cacheHit, err)
	}
	gotBytes, err := os.ReadFile(dlPath)
	if err != nil || !bytes.Equal(gotBytes, fakeVRM) {
		t.Fatalf("downloaded avatar bytes mismatch: err=%v len=%d", err, len(gotBytes))
	}
	_, cacheHit2, err := c2.GetAvatarFilePath(ctx, hash)
	if err != nil || !cacheHit2 {
		t.Fatalf("c2 second lookup expected local cacheHit=true: hit=%v err=%v", cacheHit2, err)
	}

	// VMC OSC binary relay
	fakeOSC := []byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01")
	if err := c1.SendVMC(fakeOSC); err != nil {
		t.Fatalf("c1 send vmc: %v", err)
	}
	select {
	case gotOSC := <-vmcCh:
		if !bytes.Equal(gotOSC, fakeOSC) {
			t.Fatalf("vmc payload mismatch")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for vmc relay")
	}

	// Voice binary relay
	fakePCM := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60}
	if err := c1.SendVoice(protocol.FlagVoicePCM16, fakePCM); err != nil {
		t.Fatalf("c1 send voice: %v", err)
	}
	select {
	case gotVoice := <-voiceCh:
		if !bytes.Equal(gotVoice, fakePCM) {
			t.Fatalf("voice payload mismatch")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for voice relay")
	}

	// Chat broadcast
	if err := c2.SendChat("hello lobby"); err != nil {
		t.Fatalf("c2 send chat: %v", err)
	}
	select {
	case msg := <-chatCh:
		if msg.Text != "hello lobby" || msg.Name != "Bob" {
			t.Fatalf("unexpected chat broadcast: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for chat broadcast")
	}

	// Disconnect
	c2.Disconnect()
	select {
	case left := <-leaveCh:
		if left.PlayerID != w2.PlayerID {
			t.Fatalf("unexpected leave event: %+v", left)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Bob player_leave")
	}
}
