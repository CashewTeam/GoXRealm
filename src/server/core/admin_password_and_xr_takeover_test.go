package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

func TestAdminPasswordRemoteWorldManagement(t *testing.T) {
	tmp := t.TempDir()
	cfg := DefaultConfig()
	cfg.EnableUSDWorlds = true
	cfg.AvatarCacheDir = filepath.Join(tmp, "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "covers")
	cfg.WorldsConfigPath = filepath.Join(tmp, "worlds.json")
	cfg.AdminPassword = "super-secret-world-admin"
	cfg.AdminUUIDs = []string{"11111111-1111-4111-8111-111111111111"}
	srv := NewServer(cfg)

	// Import a tiny valid .glb blob into the server store so world creation can reference it.
	glbBytes := append([]byte("glTF\x02\x00\x00\x00\x20\x00\x00\x00"), make([]byte, 20)...)
	meta, err := srv.WorldStore().ImportReader(bytes.NewReader(glbBytes), "sample.glb")
	if err != nil {
		t.Fatalf("import glb: %v", err)
	}

	guestSender := &mockSender{}
	guest, welcome, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "22222222-2222-4222-8222-222222222222",
		Name:            "Guest",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, guestSender)
	if err != nil {
		t.Fatalf("register guest: %v", err)
	}
	if !welcome.AdminPasswordEnabled {
		t.Fatal("expected welcome.AdminPasswordEnabled=true")
	}

	// Even a UUID-admin must verify the admin password when AdminPassword is configured.
	uuidAdminSender := &mockSender{}
	uuidAdmin, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "11111111-1111-4111-8111-111111111111",
		Name:            "UUIDAdmin",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, uuidAdminSender)
	if err != nil {
		t.Fatalf("register uuidAdmin: %v", err)
	}
	if _, ok := srv.ValidateWorldAdminSessionToken(uuidAdmin.SessionToken()); ok {
		t.Fatal("expected ValidateWorldAdminSessionToken=false before password verification")
	}
	if _, err := srv.AdminCreateWorld(guest.ID, protocol.WorldCreateRequest{
		Name:           "Blocked World",
		WorldAssetHash: meta.BlobHash,
	}); !errors.Is(err, ErrAdminRequired) {
		t.Fatalf("expected ErrAdminRequired before unlock, got %v", err)
	}

	// Wrong admin password must fail and remain locked.
	clearTexts(guestSender)
	wrongAuth, _ := protocol.MarshalEnvelope(protocol.TypeAdminAuth, 11, protocol.AdminAuthRequest{
		AdminAuth: vrmcrypto.ComputeAdminAuth("wrong-password", guest.SessionToken()),
	})
	srv.HandleTextMessage(guest.ID, wrongAuth)
	ev := decodeLastEnvelope(t, guestSender)
	if ev.Type != protocol.TypeError || ev.Seq != 11 {
		t.Fatalf("expected TypeError seq=11, got type=%s seq=%d", ev.Type, ev.Seq)
	}
	if srv.CanManageWorlds(guest) {
		t.Fatal("guest must remain locked after wrong password")
	}

	// Correct admin password unlocks remote world management + HTTP upload token.
	clearTexts(guestSender)
	goodAuth, _ := protocol.MarshalEnvelope(protocol.TypeAdminAuth, 12, protocol.AdminAuthRequest{
		AdminAuth: vrmcrypto.ComputeAdminAuth(cfg.AdminPassword, guest.SessionToken()),
	})
	srv.HandleTextMessage(guest.ID, goodAuth)
	ev = decodeLastEnvelope(t, guestSender)
	if ev.Type != protocol.TypeAdminAuthResult || ev.Seq != 12 {
		t.Fatalf("expected TypeAdminAuthResult seq=12, got type=%s seq=%d", ev.Type, ev.Seq)
	}
	var res protocol.AdminAuthResultData
	if err := json.Unmarshal(ev.Data, &res); err != nil || !res.OK || !res.WorldAdmin {
		t.Fatalf("unexpected admin_auth_result: err=%v data=%+v", err, res)
	}
	if _, ok := srv.ValidateWorldAdminSessionToken(guest.SessionToken()); !ok {
		t.Fatal("expected ValidateWorldAdminSessionToken=true after unlock")
	}

	created, err := srv.AdminCreateWorld(guest.ID, protocol.WorldCreateRequest{
		Name:           "Unlocked World",
		WorldAssetHash: meta.BlobHash,
	})
	if err != nil {
		t.Fatalf("AdminCreateWorld after unlock failed: %v", err)
	}
	if err := srv.AdminDeleteWorld(guest.ID, created.WorldID); err != nil {
		t.Fatalf("AdminDeleteWorld after unlock failed: %v", err)
	}

	// Rotating the admin password revokes prior unlocks.
	srv.SetAdminPassword("rotated-password")
	if srv.CanManageWorlds(guest) {
		t.Fatal("expected CanManageWorlds=false after password rotation")
	}
}

func TestNonAdminXRPlayerTakeoverSyncResetAndRelease(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	cfg.AdminUUIDs = []string{"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}
	srv := NewServer(cfg)

	xrSender := &mockSender{}
	xrPlayer, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
		Name:            "GuestXR",
		ClientType:      protocol.ClientTypeXR,
	}, xrSender)
	if err != nil {
		t.Fatalf("register xrPlayer: %v", err)
	}
	if xrPlayer.IsAdmin() {
		t.Fatal("expected xrPlayer to be non-admin")
	}

	otherSender := &mockSender{}
	otherPlayer, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		Name:            "OtherDesktop",
		ClientType:      protocol.ClientTypeDesktop,
	}, otherSender)
	if err != nil {
		t.Fatalf("register otherPlayer: %v", err)
	}

	// Non-admin XR player takes over room world.
	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 1, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(xrPlayer.ID, takeoverRaw)
	if srv.rooms[0].WorldOwnerID() != xrPlayer.ID || srv.rooms[0].WorldType() != protocol.WorldTypeXR {
		t.Fatalf("expected non-admin XR player to own XR world, got owner=%d type=%v",
			srv.rooms[0].WorldOwnerID(), srv.rooms[0].WorldType())
	}

	// Non-admin XR owner uploads spatial mesh chunks.
	syncRaw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 2, protocol.XRWorldSyncData{
		RoomID:   0,
		Revision: 1,
		Reset:    true,
		MeshUpserts: []protocol.XRMeshChunkData{{
			ID:         "guest-wall-1",
			Bounds:     [3]float32{2, 2, 0.2},
			PayloadB64: mustTestMeshPayload(t),
		}},
	})
	srv.HandleTextMessage(xrPlayer.ID, syncRaw)
	_, _, _, chunks := srv.rooms[0].SnapshotXRWorldWithEpoch()
	if len(chunks) != 1 || chunks[0].ID != "guest-wall-1" {
		t.Fatalf("expected non-admin XR sync chunk cached, got %d chunks", len(chunks))
	}

	// Non-admin XR owner can reset origin.
	clearTexts(otherSender)
	resetRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 3, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionResetOrigin,
	})
	srv.HandleTextMessage(xrPlayer.ID, resetRaw)
	if ev := decodeLastEnvelope(t, otherSender); ev.Type != protocol.TypeRoomWorldUpdated {
		t.Fatalf("expected TypeRoomWorldUpdated broadcast after reset_origin, got %s", ev.Type)
	}

	// Another non-admin CANNOT release someone else's takeover.
	clearTexts(otherSender)
	releaseRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 4, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionRelease,
	})
	srv.HandleTextMessage(otherPlayer.ID, releaseRaw)
	if ev := decodeLastEnvelope(t, otherSender); ev.Type != protocol.TypeError {
		t.Fatalf("expected TypeError when non-owner non-admin attempts release, got %s", ev.Type)
	}
	if srv.rooms[0].WorldOwnerID() != xrPlayer.ID {
		t.Fatal("owner should remain unchanged after rejected release")
	}

	// Non-admin still CANNOT call set_type.
	clearTexts(xrSender)
	setTypeRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 5, protocol.RoomWorldUpdateRequest{
		Action:    protocol.RoomWorldActionSetType,
		WorldType: protocol.WorldTypeDefault,
	})
	srv.HandleTextMessage(xrPlayer.ID, setTypeRaw)
	if ev := decodeLastEnvelope(t, xrSender); ev.Type != protocol.TypeError {
		t.Fatalf("expected TypeError when non-admin calls set_type, got %s", ev.Type)
	}

	// Non-admin XR owner CAN release their own takeover.
	srv.HandleTextMessage(xrPlayer.ID, releaseRaw)
	if srv.rooms[0].WorldOwnerID() != 0 {
		t.Fatalf("expected owner=0 after self release, got %d", srv.rooms[0].WorldOwnerID())
	}
}
