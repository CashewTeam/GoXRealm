package core

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

func decodeLastEnvelope(t *testing.T, s *mockSender) protocol.Envelope {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.texts) == 0 {
		t.Fatalf("expected at least 1 text message, got 0")
	}
	var env protocol.Envelope
	if err := json.Unmarshal(s.texts[len(s.texts)-1], &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	return env
}

func clearTexts(s *mockSender) {
	s.mu.Lock()
	s.texts = nil
	s.mu.Unlock()
}

func TestWorldCreateNonAdminAndUpdatePermissions(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	cfg.AdminUUIDs = []string{"00000000-0000-4000-8000-000000000001"}
	srv := NewServer(cfg)

	deskAdminSender := &mockSender{}
	deskAdmin, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000001",
		Name:            "DeskAdmin",
		ClientType:      protocol.ClientTypeDesktop,
	}, deskAdminSender)
	if err != nil {
		t.Fatalf("register desk admin: %v", err)
	}

	guestSender := &mockSender{}
	guest, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "00000000-0000-4000-8000-000000000002",
		Name:            "Guest",
		ClientType:      protocol.ClientTypeDesktop,
	}, guestSender)
	if err != nil {
		t.Fatalf("register guest: %v", err)
	}

	clearTexts(deskAdminSender)
	clearTexts(guestSender)

	// Non-admin CAN create a room with optional worldType=1.
	wtXR := protocol.WorldTypeXR
	createRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomCreate, 1, protocol.RoomCreateRequest{
		Name:      "GuestXRRoom",
		WorldType: &wtXR,
	})
	srv.HandleTextMessage(guest.ID, createRaw)

	env := decodeLastEnvelope(t, guestSender)
	if env.Type != protocol.TypeRoomSwitched {
		t.Fatalf("expected room_switched for non-admin create, got %s", env.Type)
	}
	var switched protocol.RoomSwitchedData
	if err := json.Unmarshal(env.Data, &switched); err != nil {
		t.Fatalf("unmarshal room_switched: %v", err)
	}
	if switched.Room.WorldType != protocol.WorldTypeXR {
		t.Fatalf("expected created room worldType=XR(1), got %v", switched.Room.WorldType)
	}

	// Non-admin CANNOT update room world.
	clearTexts(guestSender)
	setDefaultRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 2, protocol.RoomWorldUpdateRequest{
		Action:    protocol.RoomWorldActionSetType,
		WorldType: protocol.WorldTypeDefault,
	})
	srv.HandleTextMessage(guest.ID, setDefaultRaw)
	env = decodeLastEnvelope(t, guestSender)
	if env.Type != protocol.TypeError {
		t.Fatalf("expected error for non-admin room_world_update, got %s", env.Type)
	}

	// Desktop admin CANNOT takeover XR world.
	clearTexts(deskAdminSender)
	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 3, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(deskAdmin.ID, takeoverRaw)
	env = decodeLastEnvelope(t, deskAdminSender)
	if env.Type != protocol.TypeError {
		t.Fatalf("expected error for desktop takeover, got %s", env.Type)
	}
}

func TestXRWorldTakeoverSyncSubscribeResetAndDisconnectPreserve(t *testing.T) {
	const (
		xrAdminUUID = "11111111-1111-4111-8111-111111111111"
		xrPeerUUID  = "22222222-2222-4222-8222-222222222222"
		deskUUID    = "33333333-3333-4333-8333-333333333333"
		lateDeskUID = "44444444-4444-4444-8444-444444444444"
	)

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	cfg.AdminUUIDs = []string{xrAdminUUID}
	srv := NewServer(cfg)

	xrAdminSender := &mockSender{}
	xrAdmin, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            xrAdminUUID,
		Name:            "XRAdmin",
		ClientType:      protocol.ClientTypeXR,
	}, xrAdminSender)
	if err != nil {
		t.Fatalf("register xrAdmin: %v", err)
	}

	xrPeerSender := &mockSender{}
	xrPeer, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            xrPeerUUID,
		Name:            "XRPeer",
		ClientType:      protocol.ClientTypeXR,
	}, xrPeerSender)
	if err != nil {
		t.Fatalf("register xrPeer: %v", err)
	}

	deskSender := &mockSender{}
	desk, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            deskUUID,
		Name:            "DesktopViewer",
		ClientType:      protocol.ClientTypeDesktop,
	}, deskSender)
	if err != nil {
		t.Fatalf("register desk: %v", err)
	}

	if xrPeer.WorldSubscribed() {
		t.Fatalf("expected XR peer default worldSubscribed=false")
	}
	if !desk.WorldSubscribed() {
		t.Fatalf("expected Desktop default worldSubscribed=true")
	}

	clearTexts(xrAdminSender)
	clearTexts(xrPeerSender)
	clearTexts(deskSender)

	// XR admin takes over Lobby world.
	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 10, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(xrAdmin.ID, takeoverRaw)

	env := decodeLastEnvelope(t, deskSender)
	if env.Type != protocol.TypeRoomWorldUpdated {
		t.Fatalf("expected room_world_updated, got %s", env.Type)
	}
	var updated protocol.RoomWorldUpdatedData
	_ = json.Unmarshal(env.Data, &updated)
	if updated.WorldType != protocol.WorldTypeXR || updated.WorldOwnerPlayerID != xrAdmin.ID || updated.WorldOwnerName != "XRAdmin" {
		t.Fatalf("unexpected takeover broadcast: %+v", updated)
	}

	// XR admin streams meshes; subscribed desktop receives it, unsubscribed XR peer does not.
	clearTexts(xrAdminSender)
	clearTexts(xrPeerSender)
	clearTexts(deskSender)

	floorPayload, err := protocol.EncodeXRMeshPayload(
		[]int16{-1000, 0, -1000, 1000, 0, -1000, 1000, 0, 1000},
		[]uint16{0, 1, 2},
		[]uint8{protocol.XRSemanticID("FLOOR"), protocol.XRSemanticID("FLOOR"), protocol.XRSemanticID("FLOOR")},
	)
	if err != nil {
		t.Fatalf("encode floor mesh: %v", err)
	}
	tablePayload, err := protocol.EncodeXRMeshPayload(
		[]int16{0, 750, 0, 500, 750, 0, 500, 750, 500},
		[]uint16{0, 1, 2},
		[]uint8{protocol.XRSemanticID("TABLE"), protocol.XRSemanticID("TABLE"), protocol.XRSemanticID("TABLE")},
	)
	if err != nil {
		t.Fatalf("encode table mesh: %v", err)
	}

	syncRaw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 11, protocol.XRWorldSyncData{
		RoomID:   0,
		Revision: 1,
		Reset:    true,
		MeshUpserts: []protocol.XRMeshChunkData{
			{ID: "floor-1", Bounds: [3]float32{3.5, 0.1, 2.8}, PayloadB64: floorPayload},
			{ID: "table-1", Bounds: [3]float32{1.2, 0.8, 0.8}, PayloadB64: tablePayload},
		},
	})
	srv.HandleTextMessage(xrAdmin.ID, syncRaw)

	if len(xrAdminSender.texts) != 0 {
		t.Fatalf("expected uploader not echoed back xr_world_sync")
	}
	if len(xrPeerSender.texts) != 0 {
		t.Fatalf("expected unsubscribed XR peer to skip xr_world_sync, got %d", len(xrPeerSender.texts))
	}
	env = decodeLastEnvelope(t, deskSender)
	if env.Type != protocol.TypeXRWorldSync {
		t.Fatalf("expected desktop to receive xr_world_sync, got %s", env.Type)
	}

	// Non-owner cannot reset_origin.
	clearTexts(deskSender)
	resetRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 12, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionResetOrigin,
	})
	srv.HandleTextMessage(desk.ID, resetRaw)
	if decodeLastEnvelope(t, deskSender).Type != protocol.TypeError {
		t.Fatalf("expected non-owner reset_origin error")
	}

	// Active XR owner resets origin -> broadcasts room_world_updated with all members' seats.
	clearTexts(deskSender)
	srv.HandleTextMessage(xrAdmin.ID, resetRaw)
	env = decodeLastEnvelope(t, deskSender)
	if env.Type != protocol.TypeRoomWorldUpdated {
		t.Fatalf("expected room_world_updated on reset_origin, got %s", env.Type)
	}
	var resetEv protocol.RoomWorldUpdatedData
	_ = json.Unmarshal(env.Data, &resetEv)
	if len(resetEv.Seats) != 3 {
		t.Fatalf("expected 3 seats in reset_origin broadcast, got %d", len(resetEv.Seats))
	}

	// Disconnect XR owner -> worldOwnerPlayerId becomes 0, worldType remains XR, xrPlanes preserved!
	clearTexts(deskSender)
	srv.UnregisterPlayer(xrAdmin.ID, "disconnect")
	env = decodeLastEnvelope(t, deskSender)
	if env.Type != protocol.TypeRoomWorldUpdated {
		t.Fatalf("expected room_world_updated after owner disconnect, got %s", env.Type)
	}
	var dcEv protocol.RoomWorldUpdatedData
	_ = json.Unmarshal(env.Data, &dcEv)
	if dcEv.WorldType != protocol.WorldTypeXR || dcEv.WorldOwnerPlayerID != 0 {
		t.Fatalf("expected preserved XR world with cleared owner, got %+v", dcEv)
	}

	// Late desktop join: RegisterPlayer sends NO unsolicited xr_world_sync; world_subscribe(true) pulls snapshot.
	lateSender := &mockSender{}
	lateDesk, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            lateDeskUID,
		Name:            "LateDesk",
		ClientType:      protocol.ClientTypeDesktop,
	}, lateSender)
	if err != nil {
		t.Fatalf("register lateDesk: %v", err)
	}
	if len(lateSender.texts) != 0 {
		t.Fatalf("expected no unsolicited xr_world_sync during RegisterPlayer, got %d", len(lateSender.texts))
	}

	subRaw, _ := protocol.MarshalEnvelope(protocol.TypeWorldSubscribe, 20, protocol.WorldSubscribeRequest{
		Subscribed: true,
	})
	srv.HandleTextMessage(lateDesk.ID, subRaw)
	env = decodeLastEnvelope(t, lateSender)
	if env.Type != protocol.TypeXRWorldSync {
		t.Fatalf("expected xr_world_sync snapshot after world_subscribe(true), got %s", env.Type)
	}
	var snap protocol.XRWorldSyncData
	_ = json.Unmarshal(env.Data, &snap)
	if !snap.Reset || len(snap.MeshUpserts) != 2 {
		t.Fatalf("expected reset=true and 2 preserved mesh chunks, got %+v", snap)
	}

	// Make lateDesk admin and switch back to Default (0) -> clears xrMeshes.
	srv.SetAdmin(lateDeskUID, true)
	clearTexts(lateSender)
	defaultRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 21, protocol.RoomWorldUpdateRequest{
		Action:    protocol.RoomWorldActionSetType,
		WorldType: protocol.WorldTypeDefault,
	})
	srv.HandleTextMessage(lateDesk.ID, defaultRaw)

	wt, _, meshes := srv.rooms[0].SnapshotXRWorld()
	if wt != protocol.WorldTypeDefault || len(meshes) != 0 {
		t.Fatalf("expected default worldType and cleared xrMeshes, got wt=%v meshes=%d", wt, len(meshes))
	}
}

func TestPlayerRoleUpdateAndAutoReleaseXRWorld(t *testing.T) {
	const (
		adminUUID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		xrUUID    = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	cfg.AdminUUIDs = []string{adminUUID}
	srv := NewServer(cfg)

	adminSender := &mockSender{}
	admin, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            adminUUID,
		Name:            "HostAdmin",
		ClientType:      protocol.ClientTypeDesktop,
	}, adminSender)
	if err != nil {
		t.Fatalf("register admin: %v", err)
	}

	xrSender := &mockSender{}
	xr, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            xrUUID,
		Name:            "GuestXR",
		ClientType:      protocol.ClientTypeXR,
	}, xrSender)
	if err != nil {
		t.Fatalf("register xr: %v", err)
	}

	// Non-admin cannot promote self.
	clearTexts(xrSender)
	nonAdminPromote, _ := protocol.MarshalEnvelope(protocol.TypePlayerRoleUpdate, 1, protocol.PlayerRoleUpdateRequest{
		PlayerID: xr.ID,
		IsAdmin:  true,
	})
	srv.HandleTextMessage(xr.ID, nonAdminPromote)
	if decodeLastEnvelope(t, xrSender).Type != protocol.TypeError {
		t.Fatalf("expected FORBIDDEN error for non-admin role update")
	}

	// Admin cannot demote self.
	clearTexts(adminSender)
	selfDemote, _ := protocol.MarshalEnvelope(protocol.TypePlayerRoleUpdate, 2, protocol.PlayerRoleUpdateRequest{
		PlayerID: admin.ID,
		UUID:     admin.UUID,
		IsAdmin:  false,
	})
	srv.HandleTextMessage(admin.ID, selfDemote)
	if decodeLastEnvelope(t, adminSender).Type != protocol.TypeError {
		t.Fatalf("expected FORBIDDEN error for self demotion")
	}

	// Admin promotes GuestXR -> GuestXR takes over XR world.
	clearTexts(xrSender)
	grantRaw, _ := protocol.MarshalEnvelope(protocol.TypePlayerRoleUpdate, 3, protocol.PlayerRoleUpdateRequest{
		PlayerID: xr.ID,
		IsAdmin:  true,
	})
	srv.HandleTextMessage(admin.ID, grantRaw)
	if !xr.IsAdmin() {
		t.Fatalf("expected GuestXR to become admin")
	}
	env := decodeLastEnvelope(t, xrSender)
	if env.Type != protocol.TypePlayerRoleUpdated {
		t.Fatalf("expected player_role_updated, got %s", env.Type)
	}

	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 4, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(xr.ID, takeoverRaw)
	if srv.rooms[0].WorldOwnerID() != xr.ID {
		t.Fatalf("expected GuestXR to own XR world, got %d", srv.rooms[0].WorldOwnerID())
	}

	// Revoke GuestXR admin -> automatically releases XR takeover while keeping WorldTypeXR.
	clearTexts(adminSender)
	revokeRaw, _ := protocol.MarshalEnvelope(protocol.TypePlayerRoleUpdate, 5, protocol.PlayerRoleUpdateRequest{
		PlayerID: xr.ID,
		IsAdmin:  false,
	})
	srv.HandleTextMessage(admin.ID, revokeRaw)
	if xr.IsAdmin() {
		t.Fatalf("expected GuestXR admin revoked")
	}
	if srv.rooms[0].WorldOwnerID() != 0 || srv.rooms[0].WorldType() != protocol.WorldTypeXR {
		t.Fatalf("expected XR takeover auto-released with XR world preserved, got owner=%d wt=%v",
			srv.rooms[0].WorldOwnerID(), srv.rooms[0].WorldType())
	}
}

func TestXRMeshModeSyncModeSwitchAndLateReplay(t *testing.T) {
	const (
		adminUUID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		xrUUID    = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		lateUUID  = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	)

	cfg := DefaultConfig()
	cfg.ServerName = "XRMeshTest"
	cfg.AvatarCacheDir = t.TempDir()
	cfg.AdminUUIDs = []string{adminUUID}
	srv := NewServer(cfg)
	adminSender := &mockSender{}
	xrSender := &mockSender{}
	lateSender := &mockSender{}

	admin, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            adminUUID,
		Name:            "AdminPC",
		ClientType:      protocol.ClientTypeDesktop,
	}, adminSender)
	if err != nil {
		t.Fatalf("register admin: %v", err)
	}

	xr, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            xrUUID,
		Name:            "XRScanner",
		ClientType:      protocol.ClientTypeXR,
	}, xrSender)
	if err != nil {
		t.Fatalf("register xr: %v", err)
	}

	// Admin grants XR client admin so it can own XR world.
	grantRaw, _ := protocol.MarshalEnvelope(protocol.TypePlayerRoleUpdate, 1, protocol.PlayerRoleUpdateRequest{
		PlayerID: xr.ID,
		IsAdmin:  true,
	})
	srv.HandleTextMessage(admin.ID, grantRaw)

	// Admin subscribes desktop client to world updates.
	subRaw, _ := protocol.MarshalEnvelope(protocol.TypeWorldSubscribe, 2, protocol.WorldSubscribeRequest{Subscribed: true})
	srv.HandleTextMessage(admin.ID, subRaw)

	// XR owner takes over XR world.
	clearTexts(adminSender)
	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 3, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(xr.ID, takeoverRaw)

	ev := decodeLastEnvelope(t, adminSender)
	if ev.Type != protocol.TypeRoomWorldUpdated {
		t.Fatalf("expected room_world_updated, got %s", ev.Type)
	}
	var updated protocol.RoomWorldUpdatedData
	if err := json.Unmarshal(ev.Data, &updated); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if updated.WorldType != protocol.WorldTypeXR || updated.WorldOwnerPlayerID != xr.ID {
		t.Fatalf("expected XR world owned by xr, got %+v", updated)
	}

	// XR owner uploads binary mesh chunk + delta sanitization.
	payload, err := protocol.EncodeXRMeshPayload(
		[]int16{0, 0, 0, 500, 0, 0, 0, 1000, 0},
		[]uint16{0, 1, 2},
		[]uint8{protocol.XRSemanticID("WALL"), protocol.XRSemanticID("WALL"), protocol.XRSemanticID("WINDOW")},
	)
	if err != nil {
		t.Fatalf("encode mesh: %v", err)
	}

	clearTexts(adminSender)
	meshSyncRaw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 5, protocol.XRWorldSyncData{
		RoomID:   1,
		Revision: 10,
		Reset:    true,
		MeshUpserts: []protocol.XRMeshChunkData{
			{ID: "chunk-a", Bounds: [3]float32{1, 1, 0.2}, PayloadB64: payload},
			{ID: "chunk-bad", PayloadB64: "not-valid-base64"},
		},
	})
	srv.HandleTextMessage(xr.ID, meshSyncRaw)

	syncEnv := decodeLastEnvelope(t, adminSender)
	if syncEnv.Type != protocol.TypeXRWorldSync {
		t.Fatalf("expected xr_world_sync broadcast, got %s", syncEnv.Type)
	}
	var synced protocol.XRWorldSyncData
	if err := json.Unmarshal(syncEnv.Data, &synced); err != nil {
		t.Fatalf("unmarshal sync: %v", err)
	}
	if len(synced.MeshUpserts) != 1 || synced.MeshUpserts[0].ID != "chunk-a" {
		t.Fatalf("expected sanitized single mesh chunk-a, got %+v", synced)
	}

	// Late subscriber receives full mesh replay on TypeWorldSubscribe.
	late, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            lateUUID,
		Name:            "LateViewer",
		ClientType:      protocol.ClientTypeDesktop,
	}, lateSender)
	if err != nil {
		t.Fatalf("register late: %v", err)
	}
	clearTexts(lateSender)
	srv.HandleTextMessage(late.ID, subRaw)
	replayEnv := decodeLastEnvelope(t, lateSender)
	if replayEnv.Type != protocol.TypeXRWorldSync {
		t.Fatalf("expected mesh replay on subscribe, got %s", replayEnv.Type)
	}
	var replayed protocol.XRWorldSyncData
	if err := json.Unmarshal(replayEnv.Data, &replayed); err != nil {
		t.Fatalf("unmarshal replay: %v", err)
	}
	if !replayed.Reset || len(replayed.MeshUpserts) != 1 || replayed.MeshUpserts[0].ID != "chunk-a" {
		t.Fatalf("unexpected late mesh replay: %+v", replayed)
	}

	// Switching world type back to Default clears cached meshes cleanly.
	resetTypeRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 6, protocol.RoomWorldUpdateRequest{
		Action:    protocol.RoomWorldActionSetType,
		WorldType: protocol.WorldTypeDefault,
	})
	srv.HandleTextMessage(xr.ID, resetTypeRaw)
	wt, _, meshes := srv.rooms[0].SnapshotXRWorld()
	if wt != protocol.WorldTypeDefault || len(meshes) != 0 {
		t.Fatalf("expected default worldType and cleared meshes, got wt=%v meshes=%d", wt, len(meshes))
	}
}

func TestXRWorldCachesOver256ChunksAndReplaysContiguouslyUnderConcurrency(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	ownerUUID := "00000000-0000-4000-8000-000000000201"
	viewerUUID := "00000000-0000-4000-8000-000000000202"
	cfg.AdminUUIDs = []string{ownerUUID}
	srv := NewServer(cfg)

	ownerSender := &mockSender{}
	owner, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            ownerUUID,
		Name:            "XROwner",
		ClientType:      protocol.ClientTypeXR,
	}, ownerSender)
	if err != nil {
		t.Fatalf("register owner: %v", err)
	}

	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 1, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(owner.ID, takeoverRaw)

	// Build a chunk payload large enough (~3.5 KB each) so 300 chunks require multiple 256 KB replay batches.
	const vertsPerChunk = 120
	vertsMm := make([]int16, vertsPerChunk*3)
	for i := 0; i < vertsPerChunk; i++ {
		vertsMm[i*3] = int16((i * 37) % 900)
		vertsMm[i*3+1] = int16((i * 53) % 900)
		vertsMm[i*3+2] = int16((i * 71) % 900)
	}
	indices := make([]uint16, 0, (vertsPerChunk-2)*3)
	semantics := make([]uint8, vertsPerChunk)
	for i := 0; i+2 < vertsPerChunk; i++ {
		indices = append(indices, uint16(i), uint16(i+1), uint16(i+2))
		semantics[i] = uint8((i % 10) + 1)
	}
	chunkPayload, err := protocol.EncodeXRMeshPayload(vertsMm, indices, semantics)
	if err != nil {
		t.Fatalf("encode chunk: %v", err)
	}

	const totalInitialChunks = 300
	chunks := make([]protocol.XRMeshChunkData, 0, totalInitialChunks)
	for i := 0; i < totalInitialChunks; i++ {
		chunks = append(chunks, protocol.XRMeshChunkData{
			ID:         fmt.Sprintf("chunk-%04d", i),
			Bounds:     [3]float32{1, 1, 0.2},
			PayloadB64: chunkPayload,
		})
	}
	batches := protocol.BuildXRMeshSyncBatches(1, 1, chunks, 64*1024)
	if len(batches) < 2 {
		t.Fatalf("expected multi-batch upload, got %d batches", len(batches))
	}
	for _, b := range batches {
		raw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 2, b)
		srv.HandleTextMessage(owner.ID, raw)
	}

	_, _, cached := srv.rooms[0].SnapshotXRWorld()
	if len(cached) != totalInitialChunks {
		t.Fatalf("expected %d cached chunks (>256), got %d", totalInitialChunks, len(cached))
	}

	viewerSender := &mockSender{}
	viewer, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            viewerUUID,
		Name:            "Viewer",
		ClientType:      protocol.ClientTypeDesktop,
	}, viewerSender)
	if err != nil {
		t.Fatalf("register viewer: %v", err)
	}
	clearTexts(viewerSender)

	subRaw, _ := protocol.MarshalEnvelope(protocol.TypeWorldSubscribe, 3, protocol.WorldSubscribeRequest{Subscribed: true})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 15; i++ {
			rev := uint64(100 + i)
			raw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, uint32(10+i), protocol.XRWorldSyncData{
				RoomID:   1,
				Revision: rev,
				MeshUpserts: []protocol.XRMeshChunkData{{
					ID:         fmt.Sprintf("live-%02d", i),
					Bounds:     [3]float32{1, 1, 0.2},
					PayloadB64: chunkPayload,
				}},
			})
			srv.HandleTextMessage(owner.ID, raw)
		}
	}()
	go func() {
		defer wg.Done()
		srv.HandleTextMessage(viewer.ID, subRaw)
	}()
	wg.Wait()

	viewerSender.mu.Lock()
	texts := append([][]byte(nil), viewerSender.texts...)
	viewerSender.mu.Unlock()

	var syncMsgs []protocol.XRWorldSyncData
	for _, raw := range texts {
		var env protocol.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal env: %v", err)
		}
		if env.Type != protocol.TypeXRWorldSync {
			continue
		}
		var data protocol.XRWorldSyncData
		if err := json.Unmarshal(env.Data, &data); err != nil {
			t.Fatalf("unmarshal sync data: %v", err)
		}
		syncMsgs = append(syncMsgs, data)
	}
	if len(syncMsgs) == 0 || !syncMsgs[0].Reset {
		t.Fatalf("expected first sync message to be reset=true snapshot, got %+v", syncMsgs)
	}

	seen := make(map[string]struct{})
	lastRev := uint64(0)
	for _, msg := range syncMsgs {
		if msg.Reset {
			clear(seen)
			lastRev = msg.Revision
		} else if msg.Revision > 0 && lastRev > 0 && msg.Revision < lastRev {
			t.Fatalf("out-of-order revision regression: got %d after %d", msg.Revision, lastRev)
		} else if msg.Revision > 0 {
			lastRev = msg.Revision
		}
		for _, c := range msg.MeshUpserts {
			seen[c.ID] = struct{}{}
		}
	}
	for i := 0; i < totalInitialChunks; i++ {
		id := fmt.Sprintf("chunk-%04d", i)
		if _, ok := seen[id]; !ok {
			t.Fatalf("missing inactive chunk %s in viewer state (total seen=%d)", id, len(seen))
		}
	}
}
