package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vrmlanserver/src/shared/protocol"
)

func hasEnvelopeType(t *testing.T, s *mockSender, wantType string) (protocol.Envelope, bool) {
	t.Helper()
	s.mu.Lock()
	rawList := append([][]byte(nil), s.texts...)
	s.mu.Unlock()
	for i := len(rawList) - 1; i >= 0; i-- {
		var env protocol.Envelope
		if err := json.Unmarshal(rawList[i], &env); err != nil {
			t.Fatalf("unmarshal envelope: %v", err)
		}
		if env.Type == wantType {
			return env, true
		}
	}
	return protocol.Envelope{}, false
}

func TestSocialAdminRoomEditDeleteUSDLockAndRolePush(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "LockedScene.usdz")
	writeTestUSDZ(t, usdzPath, 32*1024)

	const (
		adminUUID  = "11111111-1111-4111-8111-111111111111"
		memberUUID = "22222222-2222-4222-8222-222222222222"
		socialUUID = "33333333-3333-4333-8333-333333333333"
	)

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true
	cfg.EmptyRoomTTL = 5 * time.Second
	cfg.AdminUUIDs = []string{adminUUID}

	srv := NewServer(cfg)
	defer srv.Stop()

	usdRoom, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "LockedUSD",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(USD): %v", err)
	}
	customRoom, err := srv.CreateRoom("CustomCafe", 6)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// Register admin in SOCIAL mode (not inside any room!)
	adminSender := &mockSender{}
	admin, adminWelcome, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            adminUUID,
		Name:            "SocialAdmin",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, adminSender)
	if err != nil {
		t.Fatalf("register social admin: %v", err)
	}
	if !adminWelcome.IsAdmin || admin.InRoom() {
		t.Fatalf("expected social admin with IsAdmin=true, got welcome=%+v inRoom=%v", adminWelcome, admin.InRoom())
	}

	// Register non-admin member inside customRoom
	memberSender := &mockSender{}
	member, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            memberUUID,
		Name:            "InRoomMember",
		ClientType:      protocol.ClientTypeDesktop,
		RoomID:          customRoom.RoomID,
	}, memberSender)
	if err != nil {
		t.Fatalf("register member: %v", err)
	}

	// Register non-admin observer in social mode
	socialSender := &mockSender{}
	socialGuest, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            socialUUID,
		Name:            "SocialObserver",
		ClientType:      protocol.ClientTypeXR,
		Mode:            protocol.SessionModeSocial,
	}, socialSender)
	if err != nil {
		t.Fatalf("register social observer: %v", err)
	}

	// 1. SetAdmin live notifies a social-mode player via player_role_updated
	clearTexts(socialSender)
	srv.SetAdmin(socialUUID, true)
	if env, ok := hasEnvelopeType(t, socialSender, protocol.TypePlayerRoleUpdated); !ok {
		t.Fatal("expected social-mode player to receive player_role_updated on SetAdmin(true)")
	} else {
		var roleEv protocol.PlayerRoleUpdatedData
		_ = json.Unmarshal(env.Data, &roleEv)
		if !roleEv.IsAdmin {
			t.Fatalf("expected roleEv.IsAdmin=true, got %+v", roleEv)
		}
	}
	srv.SetAdmin(socialUUID, false)

	// 2. Non-admin cannot edit or delete rooms
	clearTexts(socialSender)
	nonAdminEdit, _ := protocol.MarshalEnvelope(protocol.TypeRoomUpdate, 41, protocol.RoomUpdateRequest{
		RoomID: customRoom.RoomID,
		Name:   "HackedName",
	})
	srv.HandleTextMessage(socialGuest.ID, nonAdminEdit)
	errEnv := decodeLastEnvelope(t, socialSender)
	if errEnv.Type != protocol.TypeError || errEnv.Seq != 41 {
		t.Fatalf("expected TypeError(seq=41) for non-admin room_update, got %+v", errEnv)
	}

	// 3. Admin CANNOT edit a USD room nor switch a non-USD room to WorldTypeUSD
	if _, err := srv.UpdateClientRoom(protocol.RoomUpdateRequest{
		RoomID: usdRoom.RoomID,
		Name:   "AttemptRenameUSD",
	}); !errors.Is(err, ErrUSDWorldLocked) {
		t.Fatalf("expected ErrUSDWorldLocked editing USD room via UpdateClientRoom, got %v", err)
	}

	clearTexts(adminSender)
	usdEditRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomUpdate, 42, protocol.RoomUpdateRequest{
		RoomID: usdRoom.RoomID,
		Name:   "AttemptRenameUSD",
	})
	srv.HandleTextMessage(admin.ID, usdEditRaw)
	errEnv = decodeLastEnvelope(t, adminSender)
	var errPayload protocol.ErrorData
	_ = json.Unmarshal(errEnv.Data, &errPayload)
	if errEnv.Type != protocol.TypeError || errEnv.Seq != 42 || errPayload.Code != "WORLD_TYPE_LOCKED" {
		t.Fatalf("expected WORLD_TYPE_LOCKED(seq=42) editing USD room, got env=%+v payload=%+v", errEnv, errPayload)
	}

	clearTexts(adminSender)
	wtUSD := protocol.WorldTypeUSD
	switchToUSDRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomUpdate, 43, protocol.RoomUpdateRequest{
		RoomID:    customRoom.RoomID,
		Name:      "TryUSD",
		WorldType: &wtUSD,
	})
	srv.HandleTextMessage(admin.ID, switchToUSDRaw)
	errEnv = decodeLastEnvelope(t, adminSender)
	_ = json.Unmarshal(errEnv.Data, &errPayload)
	if errEnv.Type != protocol.TypeError || errEnv.Seq != 43 || errPayload.Code != "WORLD_TYPE_LOCKED" {
		t.Fatalf("expected WORLD_TYPE_LOCKED(seq=43) switching non-USD room to USD, got env=%+v payload=%+v", errEnv, errPayload)
	}

	// 4. Social-mode admin edits customRoom -> in-room member gets layout/world updates, ALL players get rooms_updated!
	clearTexts(adminSender)
	clearTexts(memberSender)
	clearTexts(socialSender)

	laySide := protocol.RoomLayoutSideBySide
	radius := float32(1.9)
	wtXR := protocol.WorldTypeXR
	editRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomUpdate, 44, protocol.RoomUpdateRequest{
		RoomID:      customRoom.RoomID,
		Name:        "EditedXRStudio",
		MaxPlayers:  5,
		LayoutType:  &laySide,
		RoundRadius: &radius,
		WorldType:   &wtXR,
	})
	srv.HandleTextMessage(admin.ID, editRaw)

	ackEnv := decodeLastEnvelope(t, adminSender)
	if ackEnv.Type != protocol.TypeRoomUpdated || ackEnv.Seq != 44 {
		t.Fatalf("expected room_updated(seq=44), got %+v", ackEnv)
	}
	var updatedAck protocol.RoomUpdatedData
	_ = json.Unmarshal(ackEnv.Data, &updatedAck)
	if updatedAck.Room.Name != "EditedXRStudio" || updatedAck.Room.MaxPlayers != 5 ||
		updatedAck.Room.LayoutType != protocol.RoomLayoutSideBySide || updatedAck.Room.WorldType != protocol.WorldTypeXR {
		t.Fatalf("unexpected updated room ack: %+v", updatedAck.Room)
	}
	if _, ok := hasEnvelopeType(t, memberSender, protocol.TypeRoomLayoutUpdated); !ok {
		t.Fatal("expected in-room member to receive room_layout_updated")
	}
	if _, ok := hasEnvelopeType(t, memberSender, protocol.TypeRoomWorldUpdated); !ok {
		t.Fatal("expected in-room member to receive room_world_updated")
	}
	if _, ok := hasEnvelopeType(t, socialSender, protocol.TypeRoomsUpdated); !ok {
		t.Fatal("expected social-mode observer to receive rooms_updated broadcast on room edit")
	}

	// 5. Admin cannot delete Lobby #0 or remote USD room, CAN delete custom non-USD room (evicting member + broadcasting rooms_updated)
	clearTexts(adminSender)
	delLobbyRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomDelete, 45, protocol.RoomDeleteRequest{RoomID: protocol.LobbyRoomID})
	srv.HandleTextMessage(admin.ID, delLobbyRaw)
	if env := decodeLastEnvelope(t, adminSender); env.Type != protocol.TypeError || env.Seq != 45 {
		t.Fatalf("expected error deleting Lobby #0, got %+v", env)
	}

	clearTexts(adminSender)
	delUSDRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomDelete, 46, protocol.RoomDeleteRequest{RoomID: usdRoom.RoomID})
	srv.HandleTextMessage(admin.ID, delUSDRaw)
	errEnv = decodeLastEnvelope(t, adminSender)
	_ = json.Unmarshal(errEnv.Data, &errPayload)
	if errEnv.Type != protocol.TypeError || errEnv.Seq != 46 || errPayload.Code != "WORLD_TYPE_LOCKED" {
		t.Fatalf("expected WORLD_TYPE_LOCKED deleting USD room over admin signaling, got %+v %+v", errEnv, errPayload)
	}

	clearTexts(adminSender)
	clearTexts(memberSender)
	clearTexts(socialSender)
	delCustomRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomDelete, 47, protocol.RoomDeleteRequest{RoomID: customRoom.RoomID})
	srv.HandleTextMessage(admin.ID, delCustomRaw)

	if env := decodeLastEnvelope(t, adminSender); env.Type != protocol.TypeRoomDeleted || env.Seq != 47 {
		t.Fatalf("expected room_deleted(seq=47), got %+v", env)
	}
	if member.InRoom() {
		t.Fatal("expected in-room member to be evicted back to social mode when room was deleted")
	}
	if leftEnv, ok := hasEnvelopeType(t, memberSender, protocol.TypeRoomLeft); !ok {
		t.Fatal("expected evicted member to receive room_left")
	} else {
		var left protocol.RoomLeftData
		_ = json.Unmarshal(leftEnv.Data, &left)
		if left.RoomID != customRoom.RoomID || left.Reason != "room_deleted" {
			t.Fatalf("unexpected room_left payload: %+v", left)
		}
	}
	for label, sender := range map[string]*mockSender{"socialObserver": socialSender, "evictedMember": memberSender} {
		ruEnv, ok := hasEnvelopeType(t, sender, protocol.TypeRoomsUpdated)
		if !ok {
			t.Fatalf("expected %s to receive rooms_updated after room deletion", label)
		}
		var ru protocol.RoomsUpdatedData
		_ = json.Unmarshal(ruEnv.Data, &ru)
		if ru.DeletedRoomID != customRoom.RoomID {
			t.Fatalf("expected DeletedRoomID=%d for %s, got %+v", customRoom.RoomID, label, ru)
		}
		for _, r := range ru.Rooms {
			if r.RoomID == customRoom.RoomID {
				t.Fatalf("deleted room #%d still present in rooms_updated for %s", customRoom.RoomID, label)
			}
		}
	}
}

func TestEmptyRoomTTLAutoDestroyCancelOnJoinAndBroadcast(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "PersistentUSD.usdz")
	writeTestUSDZ(t, usdzPath, 16*1024)

	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "covers")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true
	cfg.EmptyRoomTTL = 90 * time.Millisecond

	srv := NewServer(cfg)
	defer srv.Stop()

	socialSender := &mockSender{}
	socialPlayer, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "44444444-4444-4444-8444-444444444444",
		Name:            "Watcher",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, socialSender)
	if err != nil {
		t.Fatalf("register watcher: %v", err)
	}

	usdRoom, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "ForeverUSD",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(USD): %v", err)
	}

	// Even a persistent non-USD custom room MUST auto-destroy after EmptyRoomTTL of 0 players!
	persNonUSD, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "TempPersistentDefault",
		WorldType: protocol.WorldTypeDefault,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(non-USD): %v", err)
	}

	roomCancelCheck, err := srv.CreateRoom("JoinCancelRoom", 4)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// Wait 35ms (< 90ms TTL), then join roomCancelCheck to cancel its initial empty timer!
	time.Sleep(35 * time.Millisecond)
	if _, err := srv.JoinRoom(socialPlayer.ID, roomCancelCheck.RoomID); err != nil {
		t.Fatalf("JoinRoom: %v", err)
	}

	// Sleep 85ms (total 120ms > 90ms):
	// - persNonUSD remained empty for 120ms -> MUST be auto-destroyed!
	// - roomCancelCheck has 1 player -> MUST still exist (cancel-on-join verified)!
	// - Lobby #0 and usdRoom have 0 players -> MUST NEVER auto-destroy!
	time.Sleep(85 * time.Millisecond)
	if _, exists := srv.GetRoomInfo(persNonUSD.RoomID); exists {
		t.Fatalf("expected empty persistent non-USD room #%d to auto-destroy after EmptyRoomTTL", persNonUSD.RoomID)
	}
	if _, exists := srv.GetRoomInfo(roomCancelCheck.RoomID); !exists {
		t.Fatalf("occupied room #%d was wrongly reaped despite player joining before TTL!", roomCancelCheck.RoomID)
	}
	if _, exists := srv.GetRoomInfo(protocol.LobbyRoomID); !exists {
		t.Fatal("Lobby #0 must never auto-destroy")
	}
	if _, exists := srv.GetRoomInfo(usdRoom.RoomID); !exists {
		t.Fatal("USD room must never auto-destroy")
	}

	// Now player leaves roomCancelCheck -> must wait a FULL fresh 90ms from NOW before auto-destroying!
	clearTexts(socialSender)
	if _, err := srv.LeaveRoom(socialPlayer.ID, "room_leave"); err != nil {
		t.Fatalf("LeaveRoom: %v", err)
	}
	time.Sleep(35 * time.Millisecond)
	if _, exists := srv.GetRoomInfo(roomCancelCheck.RoomID); !exists {
		t.Fatalf("room #%d auto-destroyed too early after leave (expected fresh EmptyRoomTTL)", roomCancelCheck.RoomID)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, exists := srv.GetRoomInfo(roomCancelCheck.RoomID); !exists {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, exists := srv.GetRoomInfo(roomCancelCheck.RoomID); exists {
		t.Fatalf("expected room #%d to auto-destroy after fresh EmptyRoomTTL elapsed", roomCancelCheck.RoomID)
	}

	ruEnv, ok := hasEnvelopeType(t, socialSender, protocol.TypeRoomsUpdated)
	if !ok {
		t.Fatal("expected social player to receive rooms_updated broadcast when empty room auto-destroyed")
	}
	var ru protocol.RoomsUpdatedData
	_ = json.Unmarshal(ruEnv.Data, &ru)
	if ru.DeletedRoomID != roomCancelCheck.RoomID {
		t.Fatalf("expected rooms_updated DeletedRoomID=%d, got %+v", roomCancelCheck.RoomID, ru)
	}
	if _, exists := srv.GetRoomInfo(usdRoom.RoomID); !exists {
		t.Fatal("USD room must still exist after all empty non-USD rooms reaped")
	}
}

func TestWorldAndCoverStoreGarbageCollectionOnUpdateAndDelete(t *testing.T) {
	tmp := t.TempDir()
	usdz1 := filepath.Join(tmp, "WorldV1.usdz")
	glb1 := filepath.Join(tmp, "WorldV1.glb")
	cover1 := filepath.Join(tmp, "CoverV1.png")
	usdz2 := filepath.Join(tmp, "WorldV2.usdz")
	glb2 := filepath.Join(tmp, "WorldV2.glb")
	cover2 := filepath.Join(tmp, "CoverV2.png")

	if err := os.WriteFile(usdz1, bytes.Repeat([]byte("PK\x03\x04WORLD-V1-USDZ-"), 256), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(glb1, append([]byte("glTF\x02\x00\x00\x00"), bytes.Repeat([]byte("GLB-V1-"), 256)...), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTestPNG(t, cover1)

	if err := os.WriteFile(usdz2, bytes.Repeat([]byte("PK\x03\x04WORLD-V2-DIFFERENT-USDZ-"), 300), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(glb2, append([]byte("glTF\x02\x00\x00\x00"), bytes.Repeat([]byte("GLB-V2-NEW-"), 300)...), 0o644); err != nil {
		t.Fatal(err)
	}
	// Make cover2 distinct bytes from cover1
	cover2Bytes := append(writeTestPNG(t, cover2), []byte("extra-chunk")...)
	if err := os.WriteFile(cover2, cover2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}

	worldCacheDir := filepath.Join(tmp, "cache", "worlds")
	coverCacheDir := filepath.Join(tmp, "cache", "covers")
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = worldCacheDir
	cfg.CoverCacheDir = coverCacheDir
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.EnableUSDWorlds = true

	srv := NewServer(cfg)
	defer srv.Stop()

	created, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:      "GC Test Room",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdz1,
		GLBPath:   glb1,
		CoverPath: cover1,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom v1: %v", err)
	}
	oldAssetHash := created.WorldAssetHash
	oldGlbHash := created.WorldGlbHash
	oldCoverHash := created.CoverHash
	if oldAssetHash == "" || oldGlbHash == "" || oldCoverHash == "" {
		t.Fatalf("expected non-empty v1 hashes, got %+v", created)
	}

	// Plant orphan files directly on disk in world_cache and cover_cache as well
	orphanWorld := filepath.Join(worldCacheDir, "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff.vrmw")
	orphanWorldMeta := filepath.Join(worldCacheDir, "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff.meta.json")
	orphanCover := filepath.Join(coverCacheDir, "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee.png")
	_ = os.WriteFile(orphanWorld, []byte("orphan-vrmw"), 0o644)
	_ = os.WriteFile(orphanWorldMeta, []byte("{}"), 0o644)
	_ = os.WriteFile(orphanCover, []byte("orphan-cover"), 0o644)

	// 1. UpdatePersistentRoom replacing USDZ, GLB, and Cover -> old v1 files & orphans MUST be deleted immediately!
	updated, err := srv.UpdatePersistentRoom(PersistentRoomConfig{
		RoomID:    created.RoomID,
		Name:      "GC Test Room V2",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdz2,
		GLBPath:   glb2,
		CoverPath: cover2,
	})
	if err != nil {
		t.Fatalf("UpdatePersistentRoom v2: %v", err)
	}
	if updated.WorldAssetHash == oldAssetHash || updated.WorldGlbHash == oldGlbHash || updated.CoverHash == oldCoverHash {
		t.Fatalf("expected distinct v2 hashes: v1=(%s,%s,%s) v2=(%s,%s,%s)",
			oldAssetHash, oldGlbHash, oldCoverHash, updated.WorldAssetHash, updated.WorldGlbHash, updated.CoverHash)
	}

	for _, oldH := range []string{oldAssetHash, oldGlbHash} {
		if _, ok := srv.WorldStore().GetMeta(oldH); ok {
			t.Fatalf("expected old world hash %s evicted from WorldStore memory", oldH)
		}
		if _, err := os.Stat(filepath.Join(worldCacheDir, oldH+".vrmw")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected old world .vrmw %s deleted from disk, stat err=%v", oldH, err)
		}
	}
	if _, _, ok := srv.CoverStore().Has(oldCoverHash); ok {
		t.Fatalf("expected old cover hash %s evicted from CoverStore memory", oldCoverHash)
	}
	for _, orphan := range []string{orphanWorld, orphanWorldMeta, orphanCover} {
		if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected orphan cache file %s deleted, stat err=%v", orphan, err)
		}
	}

	// Verify v2 assets remain intact
	if _, ok := srv.WorldStore().GetMeta(updated.WorldAssetHash); !ok {
		t.Fatal("expected v2 USDZ asset retained in WorldStore")
	}
	if _, ok := srv.WorldStore().GetMeta(updated.WorldGlbHash); !ok {
		t.Fatal("expected v2 GLB asset retained in WorldStore")
	}
	if _, _, ok := srv.CoverStore().Has(updated.CoverHash); !ok {
		t.Fatal("expected v2 cover retained in CoverStore")
	}

	// 2. DeletePersistentRoom -> v2 world blobs and cover MUST also be pruned from memory & disk!
	if err := srv.DeletePersistentRoom(created.RoomID); err != nil {
		t.Fatalf("DeletePersistentRoom: %v", err)
	}
	if cnt, _ := srv.WorldStore().Stats(); cnt != 0 {
		t.Fatalf("expected WorldStore empty after deleting last USD room, got count=%d", cnt)
	}
	if cnt, _ := srv.CoverStore().Stats(); cnt != 0 {
		t.Fatalf("expected CoverStore empty after deleting last room with cover, got count=%d", cnt)
	}
	if _, err := os.Stat(filepath.Join(worldCacheDir, updated.WorldAssetHash+".vrmw")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected v2 USDZ .vrmw deleted from disk after room delete, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(worldCacheDir, updated.WorldGlbHash+".vrmw")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected v2 GLB .vrmw deleted from disk after room delete, err=%v", err)
	}
}

func TestLocalNonUSDRoomCoverSetPreserveReplaceClearAndCoverStoreGC(t *testing.T) {
	tmp := t.TempDir()
	cover1 := filepath.Join(tmp, "LocalCover1.png")
	cover2 := filepath.Join(tmp, "LocalCover2.png")
	writeTestPNG(t, cover1)
	c2Bytes := append(writeTestPNG(t, cover2), []byte("cover-v2-tail")...)
	if err := os.WriteFile(cover2, c2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}

	coverCacheDir := filepath.Join(tmp, "cache", "covers")
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = coverCacheDir
	cfg.EnableUSDWorlds = true

	srv := NewServer(cfg)
	defer srv.Stop()

	// 1. Set cover1 on Lobby #0 via UpdateLocalClientRoom
	info1, err := srv.UpdateLocalClientRoom(protocol.RoomUpdateRequest{
		RoomID: protocol.LobbyRoomID,
		Name:   "LobbyWithCover1",
	}, true, cover1, "")
	if err != nil {
		t.Fatalf("UpdateLocalClientRoom set cover1: %v", err)
	}
	if info1.CoverHash == "" || info1.CoverURL == "" {
		t.Fatalf("expected cover1 hash & url on Lobby #0, got %+v", info1)
	}
	hash1 := info1.CoverHash

	// 2. UpdateClientRoom (updateCover=false, e.g. omitting coverPath/coverHash) MUST preserve cover1!
	infoPreserved, err := srv.UpdateClientRoom(protocol.RoomUpdateRequest{
		RoomID: protocol.LobbyRoomID,
		Name:   "LobbyRenamedKeepCover",
	})
	if err != nil {
		t.Fatalf("UpdateClientRoom preserve cover: %v", err)
	}
	if infoPreserved.CoverHash != hash1 {
		t.Fatalf("expected existing coverHash %s preserved when updateCover=false, got %q", hash1, infoPreserved.CoverHash)
	}

	// 3. Replace cover1 with cover2 -> cover1 MUST be pruned immediately from CoverStore memory & disk!
	info2, err := srv.UpdateLocalClientRoom(protocol.RoomUpdateRequest{
		RoomID: protocol.LobbyRoomID,
		Name:   "LobbyWithCover2",
	}, true, cover2, "")
	if err != nil {
		t.Fatalf("UpdateLocalClientRoom replace cover2: %v", err)
	}
	hash2 := info2.CoverHash
	if hash2 == "" || hash2 == hash1 {
		t.Fatalf("expected new cover2 hash != %s, got %q", hash1, hash2)
	}
	if _, _, ok := srv.CoverStore().Has(hash1); ok {
		t.Fatalf("expected obsolete cover1 (%s) pruned from CoverStore after replace", hash1)
	}
	if _, err := os.Stat(filepath.Join(coverCacheDir, hash1+".png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected obsolete cover1 file deleted from disk, stat err=%v", err)
	}
	if _, _, ok := srv.CoverStore().Has(hash2); !ok {
		t.Fatalf("expected active cover2 (%s) retained in CoverStore", hash2)
	}

	// 4. Clear cover (coverPath="", coverHash="") -> room cover cleared AND cover2 pruned from CoverStore!
	infoCleared, err := srv.UpdateLocalClientRoom(protocol.RoomUpdateRequest{
		RoomID: protocol.LobbyRoomID,
		Name:   "LobbyCoverCleared",
	}, true, "", "")
	if err != nil {
		t.Fatalf("UpdateLocalClientRoom clear cover: %v", err)
	}
	if infoCleared.CoverHash != "" || infoCleared.CoverURL != "" {
		t.Fatalf("expected cleared coverHash/coverUrl, got %+v", infoCleared)
	}
	if cnt, _ := srv.CoverStore().Stats(); cnt != 0 {
		t.Fatalf("expected CoverStore empty (0 files) after clearing last room cover, got count=%d", cnt)
	}
	if _, err := os.Stat(filepath.Join(coverCacheDir, hash2+".png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cleared cover2 file deleted from disk, stat err=%v", err)
	}
}

func TestBuiltInDemoRoomDeleteProtectionAndLegacyUpgrade(t *testing.T) {
	tmp := t.TempDir()
	usdzPath := filepath.Join(tmp, "DemoClassroom.usdz")
	if err := os.WriteFile(usdzPath, []byte("PK\x03\x04demo-classroom-usdz"), 0o600); err != nil {
		t.Fatal(err)
	}

	adminUUID := "99999999-9999-4999-8999-999999999999"
	roomsPath := filepath.Join(tmp, "rooms.json")
	newCfg := func() Config {
		c := DefaultConfig()
		c.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
		c.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
		c.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
		c.RoomsConfigPath = roomsPath
		c.EnableUSDWorlds = true
		c.AdminUUIDs = []string{adminUUID}
		return c
	}

	srv := NewServer(newCfg())
	demoInfo, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:          "春季教室 (演示)",
		WorldType:     protocol.WorldTypeUSD,
		USDZPath:      usdzPath,
		IsBuiltInDemo: true,
	})
	if err != nil {
		srv.Stop()
		t.Fatalf("CreatePersistentRoom demo: %v", err)
	}
	if !demoInfo.IsBuiltInDemo {
		srv.Stop()
		t.Fatalf("expected demoInfo.IsBuiltInDemo=true, got %+v", demoInfo)
	}
	snap, ok := srv.GetRoomSnapshot(demoInfo.RoomID)
	if !ok || !snap.IsBuiltInDemo {
		srv.Stop()
		t.Fatalf("expected RoomSnapshot.IsBuiltInDemo=true, got ok=%v snap=%+v", ok, snap)
	}

	adminSender := &mockSender{}
	adminPlayer, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            adminUUID,
		Name:            "AdminTester",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, adminSender)
	if err != nil {
		srv.Stop()
		t.Fatalf("RegisterPlayer admin: %v", err)
	}

	for name, fn := range map[string]func() error{
		"DeletePersistentRoom": func() error { return srv.DeletePersistentRoom(demoInfo.RoomID) },
		"DeleteClientRoom":     func() error { return srv.DeleteClientRoom(demoInfo.RoomID) },
		"AdminDeleteRoom":      func() error { return srv.AdminDeleteRoom(adminPlayer.ID, demoInfo.RoomID) },
	} {
		err := fn()
		if !errors.Is(err, ErrBuiltInDemoRoomProtected) {
			srv.Stop()
			t.Fatalf("%s expected ErrBuiltInDemoRoomProtected, got %v", name, err)
		}
	}

	// Create a legacy persisted USD room with IsBuiltInDemo=false, then restart server and upgrade via MarkRoomBuiltInDemo.
	legacyInfo, err := srv.CreatePersistentRoom(PersistentRoomConfig{
		Name:          "旧版演示教室",
		WorldType:     protocol.WorldTypeUSD,
		USDZPath:      usdzPath,
		IsBuiltInDemo: false,
	})
	if err != nil {
		srv.Stop()
		t.Fatalf("CreatePersistentRoom legacy: %v", err)
	}
	srv.Stop()

	srv2 := NewServer(newCfg())
	defer srv2.Stop()

	reloadedDemo, ok := srv2.GetRoomInfo(demoInfo.RoomID)
	if !ok || !reloadedDemo.IsBuiltInDemo {
		t.Fatalf("expected persisted IsBuiltInDemo=true after restart, got ok=%v info=%+v", ok, reloadedDemo)
	}
	if err := srv2.DeletePersistentRoom(demoInfo.RoomID); !errors.Is(err, ErrBuiltInDemoRoomProtected) {
		t.Fatalf("expected ErrBuiltInDemoRoomProtected after restart, got %v", err)
	}

	reloadedLegacy, ok := srv2.GetRoomInfo(legacyInfo.RoomID)
	if !ok || reloadedLegacy.IsBuiltInDemo {
		t.Fatalf("expected legacy room initially IsBuiltInDemo=false, got ok=%v info=%+v", ok, reloadedLegacy)
	}
	if !srv2.MarkRoomBuiltInDemo(legacyInfo.RoomID, true) {
		t.Fatal("expected MarkRoomBuiltInDemo to return true")
	}
	upgradedLegacy, ok := srv2.GetRoomInfo(legacyInfo.RoomID)
	if !ok || !upgradedLegacy.IsBuiltInDemo {
		t.Fatalf("expected upgraded legacy room IsBuiltInDemo=true, got %+v", upgradedLegacy)
	}
	if err := srv2.DeleteClientRoom(legacyInfo.RoomID); !errors.Is(err, ErrBuiltInDemoRoomProtected) {
		t.Fatalf("expected upgraded legacy demo room protected from DeleteClientRoom, got %v", err)
	}
}
