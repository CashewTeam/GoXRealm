package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vrmlanserver/src/shared/protocol"
)

func TestWorldCatalogMigrationAndAutoPersistentRooms(t *testing.T) {
	tmp := t.TempDir()
	usdz1 := filepath.Join(tmp, "SchoolV1.usdz")
	usdz2 := filepath.Join(tmp, "SchoolV2.usdz")
	cover1 := filepath.Join(tmp, "Cover1.png")
	cover2 := filepath.Join(tmp, "Cover2.png")
	writeTestUSDZ(t, usdz1, 32*1024)
	writeTestUSDZ(t, usdz2, 48*1024)
	writeTestPNG(t, cover1)
	c2Bytes := append(writeTestPNG(t, cover2), []byte("v2")...)
	if err := os.WriteFile(cover2, c2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}

	roomsPath := filepath.Join(tmp, "rooms.json")
	worldsPath := filepath.Join(tmp, "worlds.json")

	// Seed a legacy rooms.json (no worlds.json on disk yet).
	if err := SavePersistentRooms(roomsPath, []PersistentRoomConfig{
		{
			RoomID:     1,
			Name:       "Legacy Classroom",
			MaxPlayers: 6,
			LayoutType: protocol.RoomLayoutRound,
			WorldType:  protocol.WorldTypeUSD,
			USDZPath:   usdz1,
			CoverPath:  cover1,
		},
	}); err != nil {
		t.Fatalf("seed legacy rooms.json: %v", err)
	}

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.RoomsConfigPath = roomsPath
	cfg.WorldsConfigPath = worldsPath
	cfg.EnableUSDWorlds = true
	cfg.EmptyRoomTTL = 80 * time.Millisecond

	srv := NewServer(cfg)
	defer srv.Stop()

	// 1. worlds.json must be auto-created via migration, with xr_default first + migrated world second.
	if _, err := os.Stat(worldsPath); err != nil {
		t.Fatalf("expected migrated worlds.json to exist: %v", err)
	}
	worlds := srv.ListWorlds()
	if len(worlds) != 2 {
		t.Fatalf("expected 2 worlds (xr_default + migrated), got %d: %+v", len(worlds), worlds)
	}
	if worlds[0].WorldID != protocol.BuiltInXRWorldID || !worlds[0].BuiltIn {
		t.Fatalf("expected xr_default first, got %+v", worlds[0])
	}
	migratedWorld := worlds[1]
	if migratedWorld.Name != "Legacy Classroom" || !migratedWorld.AutoCreatePersistentRoom || migratedWorld.TotalRoomCount != 1 {
		t.Fatalf("unexpected migrated world: %+v", migratedWorld)
	}

	// Built-in xr_default cannot be deleted or edited.
	if err := srv.DeleteWorld(protocol.BuiltInXRWorldID); !errors.Is(err, ErrWorldProtected) {
		t.Fatalf("expected ErrWorldProtected deleting xr_default, got %v", err)
	}

	// 2. Any player can create an ad-hoc non-persistent room under a registered USD world; it auto-reaps after EmptyRoomTTL.
	adhoc, err := srv.CreateRoomFromRequest(nil, protocol.RoomCreateRequest{
		WorldID:    migratedWorld.WorldID,
		Name:       "AdHoc Study",
		Visibility: protocol.RoomVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("CreateRoomFromRequest(USD world): %v", err)
	}
	if adhoc.WorldID != migratedWorld.WorldID || adhoc.WorldType != protocol.WorldTypeUSD || adhoc.Persistent {
		t.Fatalf("unexpected adhoc USD room: %+v", adhoc)
	}
	time.Sleep(180 * time.Millisecond)
	if _, stillExists := srv.GetRoomInfo(adhoc.RoomID); stillExists {
		t.Fatalf("expected non-persistent ad-hoc USD room #%d to auto-reap after EmptyRoomTTL", adhoc.RoomID)
	}
	// Meanwhile the persistent room #1 must remain alive!
	if _, exists := srv.GetRoomInfo(1); !exists {
		t.Fatal("expected persistent USD room #1 to remain alive")
	}

	// 3. Updating a world propagates new asset + cover to its active rooms and GCs old blobs.
	oldAssetHash := migratedWorld.WorldAssetHash
	oldCoverHash := migratedWorld.CoverHash
	updatedWorld, err := srv.UpdateWorld(WorldConfig{
		WorldID:                  migratedWorld.WorldID,
		Name:                     "Classroom V2",
		AutoCreatePersistentRoom: true,
		USDZPath:                 usdz2,
		CoverPath:                cover2,
		WorldRotationDeg:         [3]float32{0, 90, 0},
	})
	if err != nil {
		t.Fatalf("UpdateWorld: %v", err)
	}
	if updatedWorld.WorldAssetHash == oldAssetHash || updatedWorld.CoverHash == oldCoverHash {
		t.Fatalf("expected updated world hashes to change")
	}
	if _, ok := srv.WorldStore().GetMeta(oldAssetHash); ok {
		t.Fatalf("expected old world asset %s to be pruned after UpdateWorld", oldAssetHash)
	}
	if _, _, ok := srv.CoverStore().Has(oldCoverHash); ok {
		t.Fatalf("expected old cover %s to be pruned after UpdateWorld", oldCoverHash)
	}
	r1, _ := srv.GetRoomInfo(1)
	if r1.WorldAssetHash != updatedWorld.WorldAssetHash || r1.WorldName != "Classroom V2" {
		t.Fatalf("expected room #1 to inherit updated world asset & name, got %+v", r1)
	}

	// 4. Deleting a world evicts players, closes all rooms of that world, and prunes assets.
	guestSender := &mockSender{}
	guest, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "aaaaaaaa-1111-4111-8111-111111111111",
		Name:            "Guest",
		ClientType:      protocol.ClientTypeDesktop,
		RoomID:          1,
	}, guestSender)
	if err != nil {
		t.Fatalf("register guest in room #1: %v", err)
	}
	if err := srv.DeleteWorld(migratedWorld.WorldID); err != nil {
		t.Fatalf("DeleteWorld: %v", err)
	}
	if guest.InRoom() {
		t.Fatal("expected player in deleted world's room to be evicted to social mode")
	}
	if _, exists := srv.GetRoomInfo(1); exists {
		t.Fatal("expected room #1 to be closed when its world was deleted")
	}
	if cnt, _ := srv.WorldStore().Stats(); cnt != 0 {
		t.Fatalf("expected WorldStore empty after DeleteWorld, got %d", cnt)
	}
	if cnt, _ := srv.CoverStore().Stats(); cnt != 0 {
		t.Fatalf("expected CoverStore empty after DeleteWorld, got %d", cnt)
	}

	// 5. Creating a new world with AutoCreatePersistentRoom=true auto-creates 1 persistent public room
	//    and survives restart without duplication.
	wNew, err := srv.CreateWorld(WorldConfig{
		Name:                     "Cafe World",
		AutoCreatePersistentRoom: true,
		USDZPath:                 usdz2,
	})
	if err != nil {
		t.Fatalf("CreateWorld: %v", err)
	}
	if wNew.TotalRoomCount != 1 || wNew.PublicRoomCount != 1 {
		t.Fatalf("expected 1 auto-created persistent room for new world, got %+v", wNew)
	}
	_ = srv.Stop()

	srv2 := NewServer(cfg)
	defer srv2.Stop()
	wReloaded, ok := srv2.GetWorldSnapshot(wNew.WorldID)
	if !ok || wReloaded.TotalRoomCount != 1 {
		t.Fatalf("expected reloaded world %q to keep exactly 1 persistent room, got ok=%v %+v", wNew.WorldID, ok, wReloaded)
	}
}

func TestPrivateRoomMutualFriendVisibilityAndLeakGuard(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "SecretGarden.usdz")
	writeTestUSDZ(t, usdzPath, 32*1024)

	const (
		aliceUUID   = "11111111-1111-4111-8111-111111111111" // creator
		bobUUID     = "22222222-2222-4222-8222-222222222222" // mutual friend of Alice AND Eve
		charlieUUID = "33333333-3333-4333-8333-333333333333" // unilateral: has Alice, Alice does NOT have Charlie
		daveUUID    = "44444444-4444-4444-8444-444444444444" // stranger (joins by invite code)
		eveUUID     = "55555555-5555-4555-8555-555555555555" // mutual friend of Bob ONLY (Friends+ check)
	)

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.WorldsConfigPath = filepath.Join(tmp, "worlds.json")
	cfg.EnableUSDWorlds = true

	srv := NewServer(cfg)
	defer srv.Stop()

	garden, err := srv.CreateWorld(WorldConfig{
		Name:                     "Secret Garden",
		AutoCreatePersistentRoom: false,
		USDZPath:                 usdzPath,
	})
	if err != nil {
		t.Fatalf("CreateWorld: %v", err)
	}

	regSocial := func(uuid, name string, friends []string) (*Player, *mockSender) {
		t.Helper()
		ms := &mockSender{}
		p, _, err := srv.RegisterPlayer(protocol.HelloData{
			ProtocolVersion: protocol.ProtocolVersion,
			UUID:            uuid,
			Name:            name,
			ClientType:      protocol.ClientTypeDesktop,
			Mode:            protocol.SessionModeSocial,
			FriendUUIDs:     friends,
		}, ms)
		if err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
		return p, ms
	}

	alice, _ := regSocial(aliceUUID, "Alice", []string{bobUUID})
	bob, _ := regSocial(bobUUID, "Bob", []string{aliceUUID, eveUUID})
	charlie, _ := regSocial(charlieUUID, "Charlie", []string{aliceUUID})
	dave, _ := regSocial(daveUUID, "Dave", nil)
	eve, _ := regSocial(eveUUID, "Eve", []string{bobUUID})

	// Alice creates a private room under Secret Garden and joins it.
	privInfo, err := srv.CreateRoomFromRequest(alice, protocol.RoomCreateRequest{
		WorldID:    garden.WorldID,
		Name:       "Alice Secret Tea Party",
		Visibility: protocol.RoomVisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("CreateRoomFromRequest(private): %v", err)
	}
	if !privInfo.Visibility.IsPrivate() || len(privInfo.InviteCode) != InviteCodeLength {
		t.Fatalf("expected private room with %d-char invite code, got %+v", InviteCodeLength, privInfo)
	}
	inviteCode := privInfo.InviteCode

	aliceJoined, err := srv.JoinRoomWithCode(alice.ID, privInfo.RoomID, "")
	if err != nil {
		t.Fatalf("Alice join own private room: %v", err)
	}
	if aliceJoined.Room.InviteCode != inviteCode {
		t.Fatalf("expected member Alice to receive inviteCode %q, got %q", inviteCode, aliceJoined.Room.InviteCode)
	}

	// Unauthenticated HTTP endpoints MUST NOT expose private rooms or invite codes.
	if pubRooms := srv.GetRoomsResponse().Rooms; len(pubRooms) != 1 || pubRooms[0].RoomID != protocol.LobbyRoomID {
		t.Fatalf("expected unauthenticated GetRoomsResponse to only list Lobby #0, got %+v", pubRooms)
	}
	if _, ok := srv.GetPublicRoomInfo(privInfo.RoomID); ok {
		t.Fatal("expected GetPublicRoomInfo to hide private room")
	}
	// Standalone desktop server Snapshot MUST expose private room + plaintext invite code!
	snap, ok := srv.GetRoomSnapshot(privInfo.RoomID)
	if !ok || !snap.Visibility.IsPrivate() || snap.InviteCode != inviteCode {
		t.Fatalf("expected desktop RoomSnapshot to expose private room + invite code, got ok=%v %+v", ok, snap)
	}

	hasRoom := func(resp protocol.RoomsResponse, rid uint32) (protocol.RoomInfo, bool) {
		for _, r := range resp.Rooms {
			if r.RoomID == rid {
				return r, true
			}
		}
		return protocol.RoomInfo{}, false
	}

	// Bob (mutual friend of creator Alice): visible WITHOUT inviteCode leak, presence shows room + canDirectJoin=true!
	bobRoom, bobSees := hasRoom(srv.GetRoomsResponseForPlayer(bob), privInfo.RoomID)
	if !bobSees {
		t.Fatal("expected mutual friend Bob to see Alice's private room")
	}
	if bobRoom.InviteCode != "" {
		t.Fatalf("expected Bob NOT to receive invite code before joining, got %q", bobRoom.InviteCode)
	}
	bobWorlds := srv.GetWorldsResponseForPlayer(bob).Worlds
	if len(bobWorlds) < 2 || bobWorlds[1].FriendPrivateRoomCount != 1 {
		t.Fatalf("expected Bob to see FriendPrivateRoomCount=1 on garden world, got %+v", bobWorlds)
	}
	bobPres := srv.queryUsersPresenceForViewer(bob, []string{aliceUUID})
	if len(bobPres) != 1 || !bobPres[0].IsPrivateRoom || !bobPres[0].CanDirectJoin || bobPres[0].RoomID != privInfo.RoomID {
		t.Fatalf("expected Bob to see Alice's private room in presence, got %+v", bobPres)
	}

	// Charlie (unilateral friend), Dave (stranger), Eve (Bob's friend, Bob not in room yet): MUST NOT see private room!
	for label, viewer := range map[string]*Player{"Charlie": charlie, "Dave": dave, "Eve": eve} {
		if _, sees := hasRoom(srv.GetRoomsResponseForPlayer(viewer), privInfo.RoomID); sees {
			t.Fatalf("expected %s NOT to see Alice's private room", label)
		}
		pres := srv.queryUsersPresenceForViewer(viewer, []string{aliceUUID})
		if len(pres) != 1 || !pres[0].IsPrivateRoom || pres[0].CanDirectJoin || pres[0].RoomID != 0 || pres[0].RoomName != "私密房间" {
			t.Fatalf("expected %s to see redacted private room presence for Alice, got %+v", label, pres)
		}
		if _, err := srv.JoinRoomWithCode(viewer.ID, privInfo.RoomID, ""); !errors.Is(err, ErrPrivateRoomForbidden) {
			t.Fatalf("expected ErrPrivateRoomForbidden for %s direct join, got %v", label, err)
		}
	}

	// Bob direct-joins WITHOUT invite code -> succeeds, receives invite code, and NOW Eve (Bob's mutual friend) can see it!
	bobSwitched, err := srv.JoinRoomWithCode(bob.ID, privInfo.RoomID, "")
	if err != nil {
		t.Fatalf("expected mutual friend Bob to direct-join without invite code, got %v", err)
	}
	if bobSwitched.Room.InviteCode != inviteCode {
		t.Fatalf("expected joined member Bob to receive invite code, got %q", bobSwitched.Room.InviteCode)
	}
	eveRoom, eveSees := hasRoom(srv.GetRoomsResponseForPlayer(eve), privInfo.RoomID)
	if !eveSees {
		t.Fatal("expected VRC Friends+: Eve (mutual friend of in-room member Bob) should now see private room")
	}
	if len(eveRoom.FriendHintNames) == 0 || eveRoom.FriendHintNames[0] != "Bob" {
		t.Fatalf("expected Eve's room view to include FriendHintNames=[Bob], got %+v", eveRoom.FriendHintNames)
	}

	// Stranger Dave tests wrong invite codes -> rejected, and after 10 failures rate-limited;
	// Stranger Charlie tests valid invite code (lowercase + whitespace) -> succeeds!
	for i := 0; i < MaxInviteCodeFailsPerMin; i++ {
		if _, err := srv.JoinRoomWithCode(dave.ID, 0, "WRONG1"); !errors.Is(err, ErrInvalidInviteCode) {
			t.Fatalf("attempt %d: expected ErrInvalidInviteCode, got %v", i, err)
		}
	}
	if _, err := srv.JoinRoomWithCode(dave.ID, 0, inviteCode); !errors.Is(err, ErrInviteCodeRateLimited) {
		t.Fatalf("expected ErrInviteCodeRateLimited after %d bad attempts, got %v", MaxInviteCodeFailsPerMin, err)
	}

	spacedLowerCode := strings.ToLower(inviteCode[:3] + " - " + inviteCode[3:])
	charlieSwitched, err := srv.JoinRoomWithCode(charlie.ID, 0, spacedLowerCode)
	if err != nil {
		t.Fatalf("expected Charlie to join via valid invite code %q, got %v", spacedLowerCode, err)
	}
	if charlieSwitched.Room.RoomID != privInfo.RoomID || charlieSwitched.Room.InviteCode != inviteCode {
		t.Fatalf("unexpected Charlie invite-code join result: %+v", charlieSwitched.Room)
	}

	// Dynamic friend_list_sync over WebSocket: Alice removes Bob and Bob leaves -> Bob loses visibility immediately.
	if _, err := srv.LeaveRoom(bob.ID, "bye"); err != nil {
		t.Fatalf("Bob LeaveRoom: %v", err)
	}
	rawSync, _ := protocol.MarshalEnvelope(protocol.TypeFriendListSync, 9, protocol.FriendListSyncRequest{
		FriendUUIDs: []string{},
	})
	srv.HandleTextMessage(alice.ID, rawSync)
	if _, sees := hasRoom(srv.GetRoomsResponseForPlayer(bob), privInfo.RoomID); sees {
		t.Fatal("expected Bob to lose visibility immediately after Alice un-friended Bob")
	}

	// Verify WS world_list works and returns JSON WorldsResponse.
	bobSender := bob.sender.(*mockSender)
	clearTexts(bobSender)
	wlReq, _ := protocol.MarshalEnvelope(protocol.TypeWorldList, 77, nil)
	srv.HandleTextMessage(bob.ID, wlReq)
	env := decodeLastEnvelope(t, bobSender)
	if env.Type != protocol.TypeWorldList || env.Seq != 77 {
		t.Fatalf("expected world_list(seq=77), got %+v", env)
	}
	var wlResp protocol.WorldsResponse
	if err := json.Unmarshal(env.Data, &wlResp); err != nil || len(wlResp.Worlds) != 2 {
		t.Fatalf("expected 2 worlds in world_list response, err=%v resp=%+v", err, wlResp)
	}
}
