package core

import (
	"bytes"
	"testing"
	"vrmlanserver/src/shared/protocol"
)

func TestVoiceSwitchesToPCMOnlyWhileLegacyListenerPresent(t *testing.T) {
	sess := newClientSession(nil)
	c := &Client{connected: true, sess: sess, playerID: 1, players: make(map[uint32]protocol.PlayerState)}
	pcm := make([]byte, voiceSamples*2)
	check := func(want uint16) {
		t.Helper()
		if err := c.SendVoice(protocol.FlagVoicePCM16, pcm); err != nil {
			t.Fatal(err)
		}
		hdr, payload, err := protocol.DecodeBinaryFrame(<-sess.binFIFOCh)
		if err != nil || hdr.Flags != want {
			t.Fatalf("voice flags=%d, want %d: %v", hdr.Flags, want, err)
		}
		if want == protocol.FlagVoicePCM16 && !bytes.Equal(payload, pcm) {
			t.Fatal("legacy PCM changed")
		}
		if want == protocol.FlagVoiceOpus && len(payload) != 60 {
			t.Fatalf("expected 24 kbps, got %d bytes per 20 ms", len(payload))
		}
	}
	check(protocol.FlagVoicePCM16)
	sess.compactMedia = true
	c.players[2] = protocol.PlayerState{PlayerID: 2, CompactMedia: true}
	check(protocol.FlagVoiceOpus)
	c.players[3] = protocol.PlayerState{PlayerID: 3}
	check(protocol.FlagVoicePCM16)
	delete(c.players, 3)
	check(protocol.FlagVoiceOpus)
}
