package core

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

func TestServerPlayerPhotoRelayNoCacheAndLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	srv := NewServer(cfg)

	picoSender := &mockSender{}
	pico, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000011",
		Name:            "PicoUser",
		ClientType:      protocol.ClientTypeXR,
	}, picoSender)
	if err != nil {
		t.Fatalf("register pico: %v", err)
	}

	deskSender := &mockSender{}
	_, _, err = srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000012",
		Name:            "DesktopUser",
		ClientType:      protocol.ClientTypeDesktop,
	}, deskSender)
	if err != nil {
		t.Fatalf("register desktop: %v", err)
	}

	botSender := &mockSender{}
	_, _, err = srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000013",
		Name:            "BotUser",
		ClientType:      protocol.ClientTypeHeadless,
	}, botSender)
	if err != nil {
		t.Fatalf("register bot: %v", err)
	}

	clearTexts(picoSender)
	clearTexts(deskSender)
	clearTexts(botSender)

	sampleJpegB64 := base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0xff, 0xd9})
	reqRaw, _ := protocol.MarshalEnvelope(protocol.TypePlayerPhoto, 1, protocol.PlayerPhotoRequestData{
		PhotoID:  "pico-shot-1",
		MimeType: "image/jpeg",
		Width:    800,
		Height:   600,
		ImageB64: sampleJpegB64,
	})
	srv.HandleTextMessage(pico.ID, reqRaw)

	// Sender must NOT receive echoed photo.
	picoSender.mu.Lock()
	picoTexts := len(picoSender.texts)
	picoSender.mu.Unlock()
	if picoTexts != 0 {
		t.Fatalf("expected sender to receive 0 echoed photos, got %d", picoTexts)
	}

	// Desktop & Bot in the same room receive the broadcast.
	for name, s := range map[string]*mockSender{"desktop": deskSender, "bot": botSender} {
		env := decodeLastEnvelope(t, s)
		if env.Type != protocol.TypePlayerPhoto {
			t.Fatalf("%s expected %s, got %s", name, protocol.TypePlayerPhoto, env.Type)
		}
		var bcast protocol.PlayerPhotoBroadcastData
		if err := json.Unmarshal(env.Data, &bcast); err != nil {
			t.Fatalf("%s unmarshal broadcast: %v", name, err)
		}
		if bcast.PhotoID != "pico-shot-1" || bcast.PlayerID != pico.ID || bcast.ImageB64 != sampleJpegB64 || bcast.Width != 800 || bcast.Height != 600 {
			t.Fatalf("%s unexpected broadcast payload: %+v", name, bcast)
		}
	}

	// Late joiner must NOT receive any cached photo.
	lateSender := &mockSender{}
	_, _, err = srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000014",
		Name:            "LateUser",
		ClientType:      protocol.ClientTypeDesktop,
	}, lateSender)
	if err != nil {
		t.Fatalf("register late user: %v", err)
	}
	lateSender.mu.Lock()
	for _, raw := range lateSender.texts {
		if strings.Contains(string(raw), protocol.TypePlayerPhoto) {
			t.Fatalf("late joiner unexpectedly received cached player_photo: %s", string(raw))
		}
	}
	lateSender.mu.Unlock()

	// Oversized payload is rejected without relaying to peers.
	clearTexts(picoSender)
	clearTexts(deskSender)
	tooLarge := strings.Repeat("A", (protocol.MaxPlayerPhotoBytes*4)/3+2048)
	bigRaw, _ := protocol.MarshalEnvelope(protocol.TypePlayerPhoto, 2, protocol.PlayerPhotoRequestData{
		ImageB64: tooLarge,
	})
	srv.HandleTextMessage(pico.ID, bigRaw)
	errEnv := decodeLastEnvelope(t, picoSender)
	if errEnv.Type != protocol.TypeError {
		t.Fatalf("expected error for oversized photo, got %s", errEnv.Type)
	}
	deskSender.mu.Lock()
	deskCount := len(deskSender.texts)
	deskSender.mu.Unlock()
	if deskCount != 0 {
		t.Fatalf("expected oversized photo not to broadcast, got %d messages", deskCount)
	}
}
