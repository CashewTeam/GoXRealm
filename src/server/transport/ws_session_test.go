package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/protocol"
)

func TestWSSessionConflatesTransformAndVMCPreservingVoiceFIFO(t *testing.T) {
	sess := newWSSession(nil)
	defer sess.Close("test_done")

	tf1 := protocol.EncodeTransformFrame(7, 1, protocol.Transform{Pos: [3]float32{1, 0, 0}, Rot: [4]float32{0, 0, 0, 1}})
	tf2 := protocol.EncodeTransformFrame(7, 2, protocol.Transform{Pos: [3]float32{2, 0, 0}, Rot: [4]float32{0, 0, 0, 1}})
	vmc1 := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVMCOSC,
		PlayerID: 7,
		SeqNum:   10,
	}, []byte("vmc-1"))
	vmc2 := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVMCOSC,
		PlayerID: 7,
		SeqNum:   11,
	}, []byte("vmc-2"))
	otherTF := protocol.EncodeTransformFrame(9, 1, protocol.Transform{Pos: [3]float32{9, 0, 0}, Rot: [4]float32{0, 0, 0, 1}})

	voice1 := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVoice,
		PlayerID: 7,
		SeqNum:   100,
	}, []byte("v1"))
	voice2 := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVoice,
		PlayerID: 7,
		SeqNum:   101,
	}, []byte("v2"))

	if !sess.SendBinary(tf1) || !sess.SendBinary(tf2) {
		t.Fatal("expected Transform frames to enqueue")
	}
	if !sess.SendBinary(vmc1) || !sess.SendBinary(vmc2) {
		t.Fatal("expected VMC frames to enqueue")
	}
	if !sess.SendBinary(otherTF) {
		t.Fatal("expected second player Transform frame to enqueue")
	}
	if !sess.SendBinary(voice1) || !sess.SendBinary(voice2) {
		t.Fatal("expected Voice frames to enqueue")
	}

	batch := sess.motionKeys(nil)
	if len(batch) != 3 {
		t.Fatalf("expected 3 conflated realtime entries (p7 tf, p7 vmc, p9 tf), got %d", len(batch))
	}

	seen := make(map[rtFrameKey]uint32, len(batch))
	for _, key := range batch {
		_, frame := sess.takeMotion(key)
		hdr, _, err := protocol.DecodeBinaryFrame(frame)
		if err != nil {
			t.Fatalf("decode batch frame: %v", err)
		}
		seen[rtFrameKey{playerID: hdr.PlayerID, msgType: hdr.MsgType}] = hdr.SeqNum
	}
	if got := seen[rtFrameKey{playerID: 7, msgType: protocol.MsgTransform}]; got != 2 {
		t.Fatalf("expected player 7 latest Transform seq=2, got %d", got)
	}
	if got := seen[rtFrameKey{playerID: 7, msgType: protocol.MsgVMCOSC}]; got != 11 {
		t.Fatalf("expected player 7 latest VMC seq=11, got %d", got)
	}
	if got := seen[rtFrameKey{playerID: 9, msgType: protocol.MsgTransform}]; got != 1 {
		t.Fatalf("expected player 9 latest Transform seq=1, got %d", got)
	}

	if extra := sess.motionKeys(nil); len(extra) != 0 {
		t.Fatalf("expected drained latestRT map, got %d remaining", len(extra))
	}

	// Verify MsgVoice frames remained FIFO and ordered.
	f1 := sess.takeVoice()
	f2 := sess.takeVoice()
	h1, _, _ := protocol.DecodeBinaryFrame(f1)
	h2, _, _ := protocol.DecodeBinaryFrame(f2)
	if h1.SeqNum != 100 || h2.SeqNum != 101 {
		t.Fatalf("expected voice FIFO seqs 100 then 101, got %d then %d", h1.SeqNum, h2.SeqNum)
	}
}

type noopSender struct{}

func (noopSender) SendText([]byte) error  { return nil }
func (noopSender) SendBinary([]byte) bool { return true }
func (noopSender) Close(string) error     { return nil }

func TestHTTPPresenceEndpoint(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.EnableLANDiscovery = false
	cfg.AvatarCacheDir = t.TempDir()

	coreSrv := core.NewServer(cfg)
	tr := NewServer(coreSrv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := tr.Start(ctx); err != nil {
		t.Fatalf("start transport: %v", err)
	}
	defer func() { _ = tr.Stop(context.Background()) }()

	room2, err := coreSrv.CreateRoom("Cafe", 6)
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	uInRoom := "11111111-1111-4111-8111-111111111111"
	uSocial := "22222222-2222-4222-8222-222222222222"
	uOffline := "33333333-3333-4333-8333-333333333333"

	if _, _, err := coreSrv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            uInRoom,
		Name:            "Alice",
		ClientType:      protocol.ClientTypeDesktop,
		RoomID:          room2.RoomID,
	}, noopSender{}); err != nil {
		t.Fatalf("register Alice: %v", err)
	}
	if _, _, err := coreSrv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            uSocial,
		Name:            "BobSocial",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, noopSender{}); err != nil {
		t.Fatalf("register Bob: %v", err)
	}

	resp, err := http.Get("http://" + tr.Addr() + "/api/v1/presence?uuids=" + uInRoom + "," + uSocial + "," + uOffline)
	if err != nil {
		t.Fatalf("GET /api/v1/presence: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var res protocol.PresenceResultData
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode presence: %v", err)
	}
	if len(res.Users) != 3 {
		t.Fatalf("expected 3 users, got %+v", res.Users)
	}
	if !res.Users[0].Online || !res.Users[0].InRoom || res.Users[0].RoomID != room2.RoomID || res.Users[0].RoomName != "Cafe" {
		t.Fatalf("unexpected Alice presence: %+v", res.Users[0])
	}
	if !res.Users[1].Online || res.Users[1].InRoom {
		t.Fatalf("unexpected Bob social presence: %+v", res.Users[1])
	}
	if res.Users[2].Online {
		t.Fatalf("unexpected offline presence: %+v", res.Users[2])
	}
}

func TestPendingKeyframeSurvivesPoseConflation(t *testing.T) {
	s := newWSSession(nil)
	key := rtFrameKey{playerID: 3, msgType: protocol.MsgVMCOSC}
	enqueue := func(seq uint32, flags uint16) {
		frame := protocol.EncodeBinaryFrame(protocol.BinaryHeader{MsgType: key.msgType, PlayerID: key.playerID, SeqNum: seq, Flags: flags}, nil)
		if !s.SendBinary(frame) {
			t.Fatal("enqueue failed")
		}
	}
	enqueue(1, protocol.FlagPackedVMC)
	enqueue(2, protocol.FlagPackedVMC|protocol.FlagPoseDelta)
	enqueue(3, protocol.FlagPackedVMC|protocol.FlagPoseDelta)
	base, last := s.takeMotion(key)
	first, _, _ := protocol.DecodeBinaryFrame(base)
	newest, _, _ := protocol.DecodeBinaryFrame(last)
	if first.SeqNum != 1 || newest.SeqNum != 3 {
		t.Fatalf("got %d and %d", first.SeqNum, newest.SeqNum)
	}
	enqueue(4, protocol.FlagPackedVMC)
	enqueue(5, protocol.FlagPackedVMC|protocol.FlagPoseDelta)
	enqueue(6, protocol.FlagPackedVMC)
	base, last = s.takeMotion(key)
	newest, _, _ = protocol.DecodeBinaryFrame(last)
	if base != nil || newest.SeqNum != 6 {
		t.Fatal("superseded baseline leaked")
	}
}
