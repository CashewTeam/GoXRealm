package transport

import (
	"testing"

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

	batch := sess.takeLatestRT()
	if len(batch) != 3 {
		t.Fatalf("expected 3 conflated realtime entries (p7 tf, p7 vmc, p9 tf), got %d", len(batch))
	}

	seen := make(map[rtFrameKey]uint32, len(batch))
	for _, frame := range batch {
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

	if extra := sess.takeLatestRT(); len(extra) != 0 {
		t.Fatalf("expected drained latestRT map, got %d remaining", len(extra))
	}

	// Verify MsgVoice frames remained FIFO and ordered.
	if len(sess.binCh) != 2 {
		t.Fatalf("expected 2 FIFO voice frames in binCh, got %d", len(sess.binCh))
	}
	f1 := <-sess.binCh
	f2 := <-sess.binCh
	h1, _, _ := protocol.DecodeBinaryFrame(f1)
	h2, _, _ := protocol.DecodeBinaryFrame(f2)
	if h1.SeqNum != 100 || h2.SeqNum != 101 {
		t.Fatalf("expected voice FIFO seqs 100 then 101, got %d then %d", h1.SeqNum, h2.SeqNum)
	}
}
