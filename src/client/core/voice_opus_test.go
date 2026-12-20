package core

import (
	"testing"
	"vrmlanserver/src/shared/protocol"
)

func TestVoiceUsesOpusForRoomPeers(t *testing.T) {
	sess := newClientSession(nil)
	c := &Client{connected: true, sess: sess, playerID: 1, players: make(map[uint32]protocol.PlayerState)}
	pcm := make([]byte, voiceSamples*2)
	c.players[2] = protocol.PlayerState{PlayerID: 2}
	if err := c.SendVoice(protocol.FlagVoicePCM16, pcm); err != nil {
		t.Fatal(err)
	}
	hdr, payload, err := protocol.DecodeBinaryFrame(<-sess.binFIFOCh)
	if err != nil || hdr.Flags != protocol.FlagVoiceOpus || len(payload) != 60 {
		t.Fatalf("expected 24 kbps Opus, flags=%d bytes=%d err=%v", hdr.Flags, len(payload), err)
	}
}
