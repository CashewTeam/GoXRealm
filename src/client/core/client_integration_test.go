package core_test

import (
	"context"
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
	chatCh := make(chan protocol.ChatBroadcastData, 2)

	c1 := clientcore.NewClient(clientcore.Callbacks{
		OnPlayerJoin:  func(p protocol.PlayerState) { joinCh <- p },
		OnPlayerLeave: func(ev protocol.PlayerLeaveData) { leaveCh <- ev },
		OnChat:        func(msg protocol.ChatBroadcastData) { chatCh <- msg },
	})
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
		OnBinaryFrame: func(hdr protocol.BinaryHeader, _ []byte, payload []byte) {
			if hdr.MsgType == protocol.MsgTransform {
				if tf, err := protocol.DecodeTransformPayload(payload); err == nil {
					tfCh <- tf
				}
			}
		},
	})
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
