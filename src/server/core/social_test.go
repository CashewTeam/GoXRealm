package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

func decodeMockEnvelopes(t *testing.T, raw [][]byte) []protocol.Envelope {
	t.Helper()
	out := make([]protocol.Envelope, 0, len(raw))
	for _, b := range raw {
		var env protocol.Envelope
		if err := json.Unmarshal(b, &env); err != nil {
			t.Fatalf("unmarshal mock envelope %q: %v", string(b), err)
		}
		out = append(out, env)
	}
	return out
}

func TestSocialModeDoesNotLeakIntoLobby(t *testing.T) {
	srv := NewServer(DefaultConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	defer srv.Stop()

	_, pub1, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	s1 := &mockSender{}
	p1, w1, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		Name:            "SocialOnlyUser",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
		ClientPubKey:    pub1,
	}, s1)
	if err != nil {
		t.Fatalf("register social p1: %v", err)
	}
	if w1.InRoom {
		t.Fatalf("expected social mode welcome.InRoom == false, got true")
	}
	if p1.InRoom() {
		t.Fatalf("expected p1.InRoom() == false")
	}

	s2 := &mockSender{}
	p2, w2, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		Name:            "LobbyUser",
		ClientType:      protocol.ClientTypeDesktop,
	}, s2)
	if err != nil {
		t.Fatalf("register legacy room p2: %v", err)
	}
	if !w2.InRoom || w2.Room.RoomID != protocol.LobbyRoomID {
		t.Fatalf("expected legacy login in lobby room, got inRoom=%v room=%+v", w2.InRoom, w2.Room)
	}
	if len(w2.Players) != 0 {
		t.Fatalf("social user leaked into lobby players list: %+v", w2.Players)
	}

	rooms := srv.GetRoomsResponse().Rooms
	if len(rooms) == 0 || rooms[0].PlayerCount != 1 {
		t.Fatalf("expected lobby PlayerCount=1, got %+v", rooms)
	}
	if st := srv.GetStatus(); st.OnlinePlayers != 2 {
		t.Fatalf("expected OnlinePlayers=2 (1 social + 1 room), got %d", st.OnlinePlayers)
	}

	// Ensure p1 (social mode) received zero room player_join broadcasts and binary frames from p1 are ignored.
	s1.mu.Lock()
	s1Texts := len(s1.texts)
	s1.mu.Unlock()
	if s1Texts != 0 {
		t.Fatalf("social player received unexpected room broadcast texts: %d", s1Texts)
	}

	tfFrame := protocol.EncodeTransformFrame(p1.ID, 1, protocol.DefaultTransform())
	srv.HandleBinaryFrame(p1.ID, tfFrame)
	srv.HandleBinaryFrame(p2.ID, protocol.EncodeTransformFrame(p2.ID, 1, protocol.DefaultTransform()))

	s1.mu.Lock()
	s1Bins := len(s1.binaries)
	s1.mu.Unlock()
	s2.mu.Lock()
	s2Bins := len(s2.binaries)
	s2.mu.Unlock()
	if s1Bins != 0 || s2Bins != 0 {
		t.Fatalf("unexpected binary relay between social/lobby: s1Bins=%d s2Bins=%d", s1Bins, s2Bins)
	}
}

func TestSocialJoinLeaveRoomInPlace(t *testing.T) {
	srv := NewServer(DefaultConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	defer srv.Stop()

	room2, err := srv.CreateRoom("SocialLounge", 8)
	if err != nil {
		t.Fatalf("create room: %v", err)
	}

	s1 := &mockSender{}
	p1, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "11111111-1111-4111-8111-111111111111",
		Name:            "Alice",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, s1)
	if err != nil {
		t.Fatalf("register p1: %v", err)
	}

	s2 := &mockSender{}
	p2, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "22222222-2222-4222-8222-222222222222",
		Name:            "Bob",
		ClientType:      protocol.ClientTypeDesktop,
	}, s2)
	if err != nil {
		t.Fatalf("register p2: %v", err)
	}
	if _, err := srv.SwitchRoom(p2.ID, room2.RoomID); err != nil {
		t.Fatalf("switch p2 to room2: %v", err)
	}

	// p1 joins room2 via TypeRoomJoin envelope (in-place upgrade)
	joinEnv, err := protocol.MarshalEnvelope(protocol.TypeRoomJoin, 10, protocol.RoomJoinRequest{RoomID: room2.RoomID})
	if err != nil {
		t.Fatalf("marshal join: %v", err)
	}
	srv.HandleTextMessage(p1.ID, joinEnv)

	if !p1.InRoom() || p1.RoomID() != room2.RoomID {
		t.Fatalf("expected p1 in room %d, got inRoom=%v roomID=%d", room2.RoomID, p1.InRoom(), p1.RoomID())
	}
	pres := srv.queryUsersPresence([]string{p1.UUID})
	if len(pres) != 1 || !pres[0].Online || !pres[0].InRoom || pres[0].RoomID != room2.RoomID || pres[0].RoomName != "SocialLounge" {
		t.Fatalf("unexpected presence after join: %+v", pres)
	}

	// p1 leaves back to social mode via TypeRoomLeave
	leaveEnv, err := protocol.MarshalEnvelope(protocol.TypeRoomLeave, 11, struct{}{})
	if err != nil {
		t.Fatalf("marshal leave: %v", err)
	}
	srv.HandleTextMessage(p1.ID, leaveEnv)

	if p1.InRoom() {
		t.Fatalf("expected p1.InRoom() == false after room_leave")
	}
	presAfter := srv.queryUsersPresence([]string{p1.UUID})
	if len(presAfter) != 1 || !presAfter[0].Online || presAfter[0].InRoom {
		t.Fatalf("expected online social presence after room_leave, got %+v", presAfter)
	}

	s1.mu.Lock()
	envs := decodeMockEnvelopes(t, s1.texts)
	s1.mu.Unlock()
	var sawSwitched, sawLeft bool
	for _, env := range envs {
		if env.Type == protocol.TypeRoomSwitched && env.Seq == 10 {
			sawSwitched = true
		}
		if env.Type == protocol.TypeRoomLeft && env.Seq == 11 {
			sawLeft = true
		}
	}
	if !sawSwitched || !sawLeft {
		t.Fatalf("expected room_switched(seq=10) & room_left(seq=11), got switched=%v left=%v", sawSwitched, sawLeft)
	}
}

func TestEncryptedDMAndOfflineAck(t *testing.T) {
	srv := NewServer(DefaultConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	defer srv.Stop()

	priv1, pub1, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("keygen1: %v", err)
	}
	priv2, pub2, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("keygen2: %v", err)
	}

	s1 := &mockSender{}
	p1, w1, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		Name:            "SenderSocial",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
		ClientPubKey:    pub1,
	}, s1)
	if err != nil {
		t.Fatalf("register p1: %v", err)
	}
	key1, err := crypto.DeriveSessionKey(priv1, w1.ServerPubKey, "")
	if err != nil {
		t.Fatalf("derive key1: %v", err)
	}

	s2 := &mockSender{}
	p2, w2, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
		Name:            "ReceiverRoom",
		ClientType:      protocol.ClientTypeDesktop,
		ClientPubKey:    pub2,
	}, s2)
	if err != nil {
		t.Fatalf("register p2: %v", err)
	}
	key2, err := crypto.DeriveSessionKey(priv2, w2.ServerPubKey, "")
	if err != nil {
		t.Fatalf("derive key2: %v", err)
	}

	nonce, err := crypto.GenerateNonce()
	if err != nil {
		t.Fatalf("nonce: %v", err)
	}
	plainText := "你好，这是一条加密私信！"
	ct, err := crypto.EncryptWithNonce(key1, nonce, []byte(plainText))
	if err != nil {
		t.Fatalf("encrypt dm: %v", err)
	}

	dmReq := protocol.DMSendRequest{
		TargetUUID:  p2.UUID,
		ClientMsgID: "cmsg-1",
		Encrypted:   true,
		IV:          base64.StdEncoding.EncodeToString(nonce),
		Text:        base64.StdEncoding.EncodeToString(ct),
	}
	dmEnv, err := protocol.MarshalEnvelope(protocol.TypeDMSend, 1, dmReq)
	if err != nil {
		t.Fatalf("marshal dm_send: %v", err)
	}
	srv.HandleTextMessage(p1.ID, dmEnv)

	s2.mu.Lock()
	s2Envs := decodeMockEnvelopes(t, s2.texts)
	s2.mu.Unlock()

	var gotDM protocol.DMMessageData
	var foundDM bool
	for _, env := range s2Envs {
		if env.Type == protocol.TypeDMMessage {
			if err := json.Unmarshal(env.Data, &gotDM); err != nil {
				t.Fatalf("unmarshal dm_message: %v", err)
			}
			foundDM = true
		}
	}
	if !foundDM {
		t.Fatalf("expected dm_message delivered to p2")
	}
	if !gotDM.Encrypted || gotDM.FromUUID != p1.UUID || gotDM.FromName != "SenderSocial" {
		t.Fatalf("unexpected dm_message metadata: %+v", gotDM)
	}
	rxNonce, _ := base64.StdEncoding.DecodeString(gotDM.IV)
	rxCT, _ := base64.StdEncoding.DecodeString(gotDM.Text)
	decBytes, err := crypto.DecryptWithNonce(key2, rxNonce, rxCT)
	if err != nil {
		t.Fatalf("p2 decrypt failed: %v", err)
	}
	if string(decBytes) != plainText {
		t.Fatalf("decrypted text=%q want %q", string(decBytes), plainText)
	}

	// Offline target must produce dm_ack{delivered:false, reason:"offline"}
	offNonce, _ := crypto.GenerateNonce()
	offCT, _ := crypto.EncryptWithNonce(key1, offNonce, []byte("offline ping"))
	offEnv, _ := protocol.MarshalEnvelope(protocol.TypeDMSend, 2, protocol.DMSendRequest{
		TargetUUID:  "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		ClientMsgID: "cmsg-2",
		Encrypted:   true,
		IV:          base64.StdEncoding.EncodeToString(offNonce),
		Text:        base64.StdEncoding.EncodeToString(offCT),
	})
	srv.HandleTextMessage(p1.ID, offEnv)

	s1.mu.Lock()
	s1Envs := decodeMockEnvelopes(t, s1.texts)
	s1.mu.Unlock()
	var onlineAck, offlineAck *protocol.DMAckData
	for _, env := range s1Envs {
		if env.Type == protocol.TypeDMAck {
			var ack protocol.DMAckData
			if err := json.Unmarshal(env.Data, &ack); err != nil {
				t.Fatalf("unmarshal dm_ack: %v", err)
			}
			if ack.ClientMsgID == "cmsg-1" {
				cp := ack
				onlineAck = &cp
			} else if ack.ClientMsgID == "cmsg-2" {
				cp := ack
				offlineAck = &cp
			}
		}
	}
	if onlineAck == nil || !onlineAck.Delivered {
		t.Fatalf("expected delivered ack for cmsg-1, got %+v", onlineAck)
	}
	if offlineAck == nil || offlineAck.Delivered || offlineAck.Reason != "offline" {
		t.Fatalf("expected offline ack for cmsg-2, got %+v", offlineAck)
	}
}

func TestPresenceQueryAndSubscribe(t *testing.T) {
	srv := NewServer(DefaultConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	defer srv.Stop()

	room2, err := srv.CreateRoom("FriendRoom", 6)
	if err != nil {
		t.Fatalf("create room: %v", err)
	}

	watcherUUID := "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	friendUUID := "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	offlineUUID := "ffffffff-ffff-4fff-8fff-ffffffffffff"

	s1 := &mockSender{}
	p1, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            watcherUUID,
		Name:            "Watcher",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, s1)
	if err != nil {
		t.Fatalf("register watcher: %v", err)
	}

	subEnv, _ := protocol.MarshalEnvelope(protocol.TypePresenceSubscribe, 1, protocol.PresenceSubscribeRequest{
		UUIDs: []string{friendUUID, offlineUUID},
	})
	srv.HandleTextMessage(p1.ID, subEnv)

	s2 := &mockSender{}
	p2, _, err := srv.RegisterPlayer(protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            friendUUID,
		Name:            "Friend",
		ClientType:      protocol.ClientTypeDesktop,
		Mode:            protocol.SessionModeSocial,
	}, s2)
	if err != nil {
		t.Fatalf("register friend: %v", err)
	}

	joinEnv, _ := protocol.MarshalEnvelope(protocol.TypeRoomJoin, 2, protocol.RoomJoinRequest{RoomID: room2.RoomID})
	srv.HandleTextMessage(p2.ID, joinEnv)
	srv.UnregisterPlayer(p2.ID, "disconnect")

	s1.mu.Lock()
	envs := decodeMockEnvelopes(t, s1.texts)
	s1.mu.Unlock()

	var gotInitialResult bool
	var updates []protocol.UserPresence
	for _, env := range envs {
		switch env.Type {
		case protocol.TypePresenceResult:
			var res protocol.PresenceResultData
			_ = json.Unmarshal(env.Data, &res)
			if len(res.Users) == 2 && !res.Users[0].Online && !res.Users[1].Online {
				gotInitialResult = true
			}
		case protocol.TypePresenceUpdate:
			var upd protocol.PresenceUpdateData
			_ = json.Unmarshal(env.Data, &upd)
			updates = append(updates, upd.User)
		}
	}
	if !gotInitialResult {
		t.Fatalf("expected initial presence_result with 2 offline users")
	}
	if len(updates) < 3 {
		t.Fatalf("expected >=3 presence updates (online social, in-room FriendRoom, offline), got %+v", updates)
	}
	last := updates[len(updates)-1]
	if last.UUID != friendUUID || last.Online {
		t.Fatalf("expected final presence update to be offline for friend, got %+v", last)
	}
	var sawInRoom bool
	for _, u := range updates {
		if u.UUID == friendUUID && u.Online && u.InRoom && u.RoomID == room2.RoomID && u.RoomName == "FriendRoom" {
			sawInRoom = true
		}
	}
	if !sawInRoom {
		t.Fatalf("expected presence_update showing Friend in FriendRoom, got %+v", updates)
	}
}
