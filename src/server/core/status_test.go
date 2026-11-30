package core

import (
	"encoding/json"
	"strings"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

func TestServerPlayerStatusRelayValidationAndTTL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	srv := NewServer(cfg)

	botSender := &mockSender{}
	bot, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000021",
		Name:            "BotPlayer",
		ClientType:      protocol.ClientTypeHeadless,
	}, botSender)
	if err != nil {
		t.Fatalf("register bot: %v", err)
	}

	peerSender := &mockSender{}
	_, _, err = srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000022",
		Name:            "PicoPeer",
		ClientType:      protocol.ClientTypeXR,
	}, peerSender)
	if err != nil {
		t.Fatalf("register peer: %v", err)
	}

	clearTexts(botSender)
	clearTexts(peerSender)

	// 1. Default thinking status -> defaults text="思考中", clamps excessive ttlMs to 120000, broadcasts to room including sender.
	rawThinking, _ := protocol.MarshalEnvelope(protocol.TypePlayerStatus, 1, protocol.PlayerStatusRequestData{
		Status: "thinking",
		TTLMs:  999999,
	})
	srv.HandleTextMessage(bot.ID, rawThinking)

	for name, s := range map[string]*mockSender{"bot": botSender, "peer": peerSender} {
		env := decodeLastEnvelope(t, s)
		if env.Type != protocol.TypePlayerStatus {
			t.Fatalf("%s expected %s, got %s", name, protocol.TypePlayerStatus, env.Type)
		}
		var bcast protocol.PlayerStatusBroadcastData
		if err := json.Unmarshal(env.Data, &bcast); err != nil {
			t.Fatalf("%s unmarshal broadcast: %v", name, err)
		}
		if bcast.PlayerID != bot.ID || bcast.Status != protocol.PlayerStatusThinking || bcast.Text != "思考中" || bcast.TTLMs != protocol.MaxPlayerStatusTTLMs {
			t.Fatalf("%s unexpected thinking broadcast: %+v", name, bcast)
		}
	}

	// 2. Clear status -> clears text and ttlMs=0.
	clearTexts(botSender)
	clearTexts(peerSender)
	rawClear, _ := protocol.MarshalEnvelope(protocol.TypePlayerStatus, 2, protocol.PlayerStatusRequestData{
		Status: "",
		Text:   "ignored",
		TTLMs:  5000,
	})
	srv.HandleTextMessage(bot.ID, rawClear)

	env := decodeLastEnvelope(t, peerSender)
	var bcastClear protocol.PlayerStatusBroadcastData
	if err := json.Unmarshal(env.Data, &bcastClear); err != nil {
		t.Fatalf("unmarshal clear: %v", err)
	}
	if bcastClear.Status != "" || bcastClear.Text != "" || bcastClear.TTLMs != 0 {
		t.Fatalf("expected cleared status payload, got %+v", bcastClear)
	}

	// 3. Unknown status -> error back to sender, nothing relayed to peer.
	clearTexts(botSender)
	clearTexts(peerSender)
	rawInvalid, _ := protocol.MarshalEnvelope(protocol.TypePlayerStatus, 3, protocol.PlayerStatusRequestData{
		Status: "flying",
	})
	srv.HandleTextMessage(bot.ID, rawInvalid)
	errEnv := decodeLastEnvelope(t, botSender)
	if errEnv.Type != protocol.TypeError || !strings.Contains(string(errEnv.Data), "INVALID_PLAYER_STATUS") {
		t.Fatalf("expected INVALID_PLAYER_STATUS error, got %s %s", errEnv.Type, string(errEnv.Data))
	}
	peerSender.mu.Lock()
	peerTexts := len(peerSender.texts)
	peerSender.mu.Unlock()
	if peerTexts != 0 {
		t.Fatalf("expected invalid status not to broadcast to peer, got %d messages", peerTexts)
	}
}
