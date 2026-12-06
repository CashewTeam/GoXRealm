package core

import (
	"encoding/json"
	"fmt"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

func mustTestMeshPayload(t *testing.T) string {
	t.Helper()
	payload, err := protocol.EncodeXRMeshPayload(
		[]int16{0, 0, 0, 500, 0, 0, 0, 1000, 0},
		[]uint16{0, 1, 2},
		[]uint8{protocol.XRSemanticID("WALL"), protocol.XRSemanticID("WALL"), protocol.XRSemanticID("WALL")},
	)
	if err != nil {
		t.Fatalf("EncodeXRMeshPayload failed: %v", err)
	}
	return payload
}

func TestRoomAtomicMultiBatchResetWorldEpochAndSwitchRoomSubscriptionReset(t *testing.T) {
	const (
		adminUUID  = "55555555-5555-4555-8555-555555555555"
		viewerUUID = "66666666-6666-4666-8666-666666666666"
	)
	cfg := DefaultConfig()
	cfg.AvatarCacheDir = t.TempDir()
	cfg.AdminUUIDs = []string{adminUUID}
	srv := NewServer(cfg)

	ownerSender := &mockSender{}
	owner, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            adminUUID,
		Name:            "XROwner",
		ClientType:      protocol.ClientTypeXR,
	}, ownerSender)
	if err != nil {
		t.Fatalf("register owner: %v", err)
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

	// First takeover: WorldEpoch=1
	takeoverRaw, _ := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, 1, protocol.RoomWorldUpdateRequest{
		Action: protocol.RoomWorldActionTakeover,
	})
	srv.HandleTextMessage(owner.ID, takeoverRaw)

	ev := decodeLastEnvelope(t, viewerSender)
	var worldEv1 protocol.RoomWorldUpdatedData
	if err := json.Unmarshal(ev.Data, &worldEv1); err != nil {
		t.Fatalf("unmarshal worldEv1: %v", err)
	}
	if worldEv1.WorldEpoch != 1 {
		t.Fatalf("expected initial WorldEpoch=1, got %d", worldEv1.WorldEpoch)
	}

	payload := mustTestMeshPayload(t)
	// Seed 1 initial chunk
	seedRaw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 2, protocol.XRWorldSyncData{
		RoomID:   0,
		Revision: 1,
		Reset:    true,
		MeshUpserts: []protocol.XRMeshChunkData{{
			ID:         "old-seed",
			Bounds:     [3]float32{1, 1, 1},
			PayloadB64: payload,
		}},
	})
	srv.HandleTextMessage(owner.ID, seedRaw)

	// Re-takeover: WorldEpoch=2 and clears old cached chunks
	clearTexts(viewerSender)
	srv.HandleTextMessage(owner.ID, takeoverRaw)
	ev = decodeLastEnvelope(t, viewerSender)
	var worldEv2 protocol.RoomWorldUpdatedData
	if err := json.Unmarshal(ev.Data, &worldEv2); err != nil {
		t.Fatalf("unmarshal worldEv2: %v", err)
	}
	if worldEv2.WorldEpoch != 2 {
		t.Fatalf("expected second takeover WorldEpoch=2, got %d", worldEv2.WorldEpoch)
	}
	_, _, epochAfterTakeover, cachedAfterTakeover := srv.rooms[0].SnapshotXRWorldWithEpoch()
	if epochAfterTakeover != 2 || len(cachedAfterTakeover) != 0 {
		t.Fatalf("expected TakeoverXRWorld to clear cached chunks and bump epoch=2, got epoch=%d cached=%d",
			epochAfterTakeover, len(cachedAfterTakeover))
	}

	// Stage a 3-batch reset upload on Lobby room
	chunks := make([]protocol.XRMeshChunkData, 6)
	for i := range chunks {
		chunks[i] = protocol.XRMeshChunkData{
			ID:         fmt.Sprintf("new-chunk-%d", i),
			Bounds:     [3]float32{1, 1, 1},
			PayloadB64: payload,
		}
	}
	batches := protocol.BuildXRMeshSyncBatches(0, 1, chunks, 240)
	if len(batches) < 2 {
		t.Fatalf("expected multiple batches, got %d", len(batches))
	}

	clearTexts(viewerSender)
	// Send all batches except the final one: SnapshotXRWorldWithEpoch must still stay empty and viewer gets nothing yet.
	for i := 0; i < len(batches)-1; i++ {
		raw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, uint32(10+i), batches[i])
		srv.HandleTextMessage(owner.ID, raw)
		_, _, _, midCached := srv.rooms[0].SnapshotXRWorldWithEpoch()
		if len(midCached) != 0 {
			t.Fatalf("expected staged multi-batch reset to not expose partial snapshot at batch %d, got %d", i, len(midCached))
		}
	}
	viewerSender.mu.Lock()
	midTexts := len(viewerSender.texts)
	viewerSender.mu.Unlock()
	if midTexts != 0 {
		t.Fatalf("expected 0 broadcast frames before final staged batch, got %d", midTexts)
	}

	// Final batch commits atomically and broadcasts complete snapshot with WorldEpoch & TotalChunks.
	finalRaw, _ := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 99, batches[len(batches)-1])
	srv.HandleTextMessage(owner.ID, finalRaw)

	_, rev, epoch, finalCached := srv.rooms[0].SnapshotXRWorldWithEpoch()
	if rev != 1 || epoch != 2 || len(finalCached) != len(chunks) {
		t.Fatalf("expected atomic commit rev=1 epoch=2 count=%d, got rev=%d epoch=%d count=%d",
			len(chunks), rev, epoch, len(finalCached))
	}

	viewerSender.mu.Lock()
	delivered := append([][]byte(nil), viewerSender.texts...)
	viewerSender.mu.Unlock()
	if len(delivered) == 0 {
		t.Fatalf("expected replayed snapshot batches to viewer, got 0")
	}
	replayedCount := 0
	for i, rawMsg := range delivered {
		var envMsg protocol.Envelope
		if err := json.Unmarshal(rawMsg, &envMsg); err != nil {
			t.Fatalf("unmarshal delivered %d: %v", i, err)
		}
		var syncData protocol.XRWorldSyncData
		if err := json.Unmarshal(envMsg.Data, &syncData); err != nil {
			t.Fatalf("unmarshal syncData %d: %v", i, err)
		}
		if syncData.WorldEpoch != 2 || syncData.TotalChunks != len(chunks) || syncData.BatchIndex != i || syncData.BatchCount != len(delivered) {
			t.Fatalf("unexpected delivered batch %d metadata: %+v", i, syncData)
		}
		if (i == 0 && !syncData.Reset) || (i > 0 && syncData.Reset) {
			t.Fatalf("unexpected delivered batch %d reset=%v", i, syncData.Reset)
		}
		replayedCount += len(syncData.MeshUpserts)
	}
	if replayedCount != len(chunks) {
		t.Fatalf("expected %d replayed chunks across delivered batches, got %d", len(chunks), replayedCount)
	}

	// Switching room resets player.WorldSubscribed() to false.
	if !viewer.WorldSubscribed() {
		t.Fatalf("expected viewer WorldSubscribed=true before room switch")
	}
	info, err := srv.CreateRoom("SecondRoom", 4, protocol.RoomLayoutRound)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if _, err := srv.SwitchRoom(viewer.ID, info.RoomID); err != nil {
		t.Fatalf("SwitchRoom: %v", err)
	}
	if viewer.WorldSubscribed() {
		t.Fatalf("expected SwitchRoom to reset viewer WorldSubscribed=false")
	}
}
