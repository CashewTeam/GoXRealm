package core

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

type mockSender struct {
	mu       sync.Mutex
	texts    [][]byte
	binaries [][]byte
	closed   bool
}

func (m *mockSender) SendText(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]byte(nil), data...)
	m.texts = append(m.texts, cp)
	return nil
}

func (m *mockSender) SendBinary(data []byte) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]byte(nil), data...)
	m.binaries = append(m.binaries, cp)
	return true
}

func (m *mockSender) Close(string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

func TestServerJoinRelayAndAntiSpoof(t *testing.T) {
	srv := NewServer(DefaultConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	defer srv.Stop()

	s1 := &mockSender{}
	p1, w1, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		Name:            "Alice",
		ClientType:      protocol.ClientTypeDesktop,
	}, s1)
	if err != nil {
		t.Fatalf("register p1: %v", err)
	}
	if w1.Room.RoomID != 0 || len(w1.Players) != 0 {
		t.Fatalf("unexpected welcome1: %+v", w1)
	}

	s2 := &mockSender{}
	p2, w2, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		Name:            "Bob",
		ClientType:      protocol.ClientTypeDesktop,
	}, s2)
	if err != nil {
		t.Fatalf("register p2: %v", err)
	}
	if len(w2.Players) != 1 || w2.Players[0].PlayerID != p1.ID {
		t.Fatalf("expected p1 in welcome2, got %+v", w2.Players)
	}
	if len(s1.texts) != 1 {
		t.Fatalf("expected player_join sent to p1, got %d texts", len(s1.texts))
	}

	// Send transform from p1 with a spoofed playerID (9999); server must overwrite with p1.ID.
	tf := protocol.Transform{Pos: [3]float32{1.5, 0, -2.25}, Rot: [4]float32{0, 0.707, 0, 0.707}}
	frame := protocol.EncodeTransformFrame(9999, 42, tf)
	srv.HandleBinaryFrame(p1.ID, frame)

	if len(s2.binaries) != 1 {
		t.Fatalf("expected 1 binary frame relayed to p2, got %d", len(s2.binaries))
	}
	hdr, payload, err := protocol.DecodeBinaryFrame(s2.binaries[0])
	if err != nil {
		t.Fatalf("decode relayed frame: %v", err)
	}
	if hdr.PlayerID != p1.ID || hdr.SeqNum != 42 || hdr.MsgType != protocol.MsgTransform {
		t.Fatalf("unexpected relayed header: %+v", hdr)
	}
	gotTF, err := protocol.DecodeTransformPayload(payload)
	if err != nil || gotTF.Pos != tf.Pos {
		t.Fatalf("unexpected relayed transform: %+v, err=%v", gotTF, err)
	}

	// Ping/Pong check.
	pingRaw, _ := protocol.MarshalEnvelope(protocol.TypePing, 7, protocol.PingData{T: 123456})
	srv.HandleTextMessage(p2.ID, pingRaw)
	if len(s2.texts) != 1 {
		t.Fatalf("expected pong to p2, got %d", len(s2.texts))
	}
	var pongEnv protocol.Envelope
	_ = json.Unmarshal(s2.texts[0], &pongEnv)
	if pongEnv.Type != protocol.TypePong || pongEnv.Seq != 7 {
		t.Fatalf("unexpected pong envelope: %+v", pongEnv)
	}

	// Disconnect p2 -> p1 receives player_leave.
	srv.UnregisterPlayer(p2.ID, "disconnect")
	if len(s1.texts) != 2 {
		t.Fatalf("expected player_leave sent to p1, got %d texts", len(s1.texts))
	}
}
