package core_test

import (
	"bytes"
	"context"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/mobile"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func TestEndToEndTwoClientsInLobby(t *testing.T) {
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = t.TempDir()
	cfg.RoomPassword = "friends-lan-2026"
	cfg.EmptyRoomTTL = 40 * time.Millisecond
	srvCore := servercore.NewServer(cfg)
	gw := transport.NewServer(srvCore)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer stopCancel()
		_ = gw.Stop(stopCtx)
	}()

	// Wrong password must be rejected
	badClient := clientcore.NewClient(clientcore.Callbacks{})
	if _, err := badClient.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "Intruder",
		ClientType: protocol.ClientTypeDesktop,
		Password:   "wrong-pw",
	}); err == nil {
		t.Fatal("expected wrong password to be rejected")
	}

	joinCh := make(chan protocol.PlayerState, 4)
	leaveCh := make(chan protocol.PlayerLeaveData, 4)
	tfCh := make(chan protocol.Transform, 4)
	vmcCh := make(chan []byte, 4)
	voiceCh := make(chan []byte, 4)
	avatarCh := make(chan protocol.AvatarUpdatedData, 4)
	chatCh := make(chan protocol.ChatBroadcastData, 4)
	switched1Ch := make(chan protocol.RoomSwitchedData, 2)
	switched2Ch := make(chan protocol.RoomSwitchedData, 2)

	c1 := clientcore.NewClient(clientcore.Callbacks{
		OnPlayerJoin:   func(p protocol.PlayerState) { joinCh <- p },
		OnPlayerLeave:  func(ev protocol.PlayerLeaveData) { leaveCh <- ev },
		OnChat:         func(msg protocol.ChatBroadcastData) { chatCh <- msg },
		OnRoomSwitched: func(ev protocol.RoomSwitchedData) { switched1Ch <- ev },
	})
	_ = c1.SetAvatarCacheDir(t.TempDir())
	defer c1.Disconnect()

	w1, err := c1.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "Alice",
		ClientType: protocol.ClientTypeDesktop,
		Password:   cfg.RoomPassword,
	})
	if err != nil {
		t.Fatalf("c1 connect: %v", err)
	}
	if !c1.IsEncrypted() {
		t.Fatal("expected c1 session to be encrypted via X25519 + AES-256-GCM")
	}

	c2 := clientcore.NewClient(clientcore.Callbacks{
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) { avatarCh <- ev },
		OnRoomSwitched: func(ev protocol.RoomSwitchedData) { switched2Ch <- ev },
		OnBinaryFrame: func(hdr protocol.BinaryHeader, _ []byte, payload []byte) {
			switch hdr.MsgType {
			case protocol.MsgTransform:
				if tf, err := protocol.DecodeTransformPayload(payload); err == nil {
					tfCh <- tf
				}
			case protocol.MsgVMCOSC:
				vmcCh <- append([]byte(nil), payload...)
			case protocol.MsgVoice:
				voiceCh <- append([]byte(nil), payload...)
			}
		},
	})
	_ = c2.SetAvatarCacheDir(t.TempDir())
	defer c2.Disconnect()

	w2, err := c2.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "Bob",
		ClientType: protocol.ClientTypeDesktop,
		Password:   cfg.RoomPassword,
	})
	if err != nil {
		t.Fatalf("c2 connect: %v", err)
	}
	if !c2.IsEncrypted() {
		t.Fatal("expected c2 session to be encrypted")
	}
	if len(w2.Players) != 1 || w2.Players[0].PlayerID != w1.PlayerID {
		t.Fatalf("c2 expected Alice in welcome snapshot, got %+v", w2.Players)
	}

	select {
	case joined := <-joinCh:
		if joined.PlayerID != w2.PlayerID || joined.Name != "Bob" {
			t.Fatalf("unexpected join event: %+v", joined)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Bob player_join")
	}

	// Transform relay
	wantTF := protocol.Transform{Pos: [3]float32{3.5, 0.5, -4.0}, Rot: [4]float32{0, 1, 0, 0}}
	if err := c1.SendTransform(wantTF); err != nil {
		t.Fatalf("c1 send transform: %v", err)
	}
	select {
	case gotTF := <-tfCh:
		if gotTF.Pos != wantTF.Pos {
			t.Fatalf("transform mismatch: got %+v, want %+v", gotTF, wantTF)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for transform relay")
	}

	// Encrypted VRM upload -> verify server disk holds ciphertext (NOT plaintext!) -> c2 downloads & decrypts!
	fakeVRM := bytes.Repeat([]byte("SECRET-PAID-VRM-MODEL-DATA"), 128)
	hash, uploaded, err := c1.UploadAndAnnounceAvatar(ctx, fakeVRM, "secret.vrm")
	if err != nil || !uploaded {
		t.Fatalf("encrypted upload failed: uploaded=%v err=%v", uploaded, err)
	}
	f, _, _, err := srvCore.AvatarStore().Open(hash)
	if err != nil {
		t.Fatalf("server open cached blob: %v", err)
	}
	diskBytes := make([]byte, len(fakeVRM)+64)
	n, _ := f.Read(diskBytes)
	_ = f.Close()
	if bytes.Contains(diskBytes[:n], []byte("SECRET-PAID-VRM")) {
		t.Fatal("server disk cache contains plaintext VRM data! Expected AES-256-GCM ciphertext")
	}

	var avEv protocol.AvatarUpdatedData
	select {
	case avEv = <-avatarCh:
		if avEv.PlayerID != w1.PlayerID || avEv.AvatarHash != hash || !avEv.Encrypted || avEv.IV == "" {
			t.Fatalf("unexpected encrypted avatar_updated: %+v", avEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for avatar_updated")
	}

	decryptedVRM, cacheHit, err := c2.GetAvatarBytes(ctx, hash, avEv.Encrypted, avEv.IV)
	if err != nil || cacheHit || !bytes.Equal(decryptedVRM, fakeVRM) {
		t.Fatalf("c2 decrypt avatar failed: hit=%v err=%v match=%v", cacheHit, err, bytes.Equal(decryptedVRM, fakeVRM))
	}
	_, cacheHit2, err := c2.GetAvatarBytes(ctx, hash, avEv.Encrypted, avEv.IV)
	if err != nil || !cacheHit2 {
		t.Fatalf("c2 second lookup expected local cacheHit=true: hit=%v err=%v", cacheHit2, err)
	}

	// VMC OSC binary relay
	fakeOSC := []byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01")
	if err := c1.SendVMC(fakeOSC); err != nil {
		t.Fatalf("c1 send vmc: %v", err)
	}
	select {
	case gotOSC := <-vmcCh:
		if !bytes.Equal(gotOSC, fakeOSC) {
			t.Fatalf("vmc payload mismatch")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for vmc relay")
	}

	// Encrypted Voice binary relay (automatically encrypted by c1, decrypted by c2!)
	fakePCM := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}
	if err := c1.SendVoice(protocol.FlagVoicePCM16, fakePCM); err != nil {
		t.Fatalf("c1 send voice: %v", err)
	}
	select {
	case gotVoice := <-voiceCh:
		if !bytes.Equal(gotVoice, fakePCM) {
			t.Fatalf("decrypted voice mismatch: got %x want %x", gotVoice, fakePCM)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for encrypted voice relay")
	}

	// Encrypted Chat broadcast (automatically encrypted by c2, decrypted by c1!)
	if err := c2.SendChat("encrypted hello lobby"); err != nil {
		t.Fatalf("c2 send chat: %v", err)
	}
	select {
	case msg := <-chatCh:
		if msg.Text != "encrypted hello lobby" || msg.Name != "Bob" || msg.Encrypted {
			t.Fatalf("unexpected decrypted chat broadcast: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for chat broadcast")
	}

	// Multi-room: c1 creates "VIP Lounge", auto-switches into it; c2 switches into it too!
	if err := c1.CreateRoom("VIP Lounge", 8); err != nil {
		t.Fatalf("create room: %v", err)
	}
	var newRoomID uint32
	select {
	case sw := <-switched1Ch:
		if sw.Room.RoomID == 0 || sw.Room.Name != "VIP Lounge" {
			t.Fatalf("unexpected room_switched for c1: %+v", sw)
		}
		newRoomID = sw.Room.RoomID
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for c1 room_switched")
	}

	rooms, err := c2.FetchRooms(ctx)
	if err != nil || len(rooms) != 2 {
		t.Fatalf("expected 2 rooms (Lobby + VIP Lounge), got %+v err=%v", rooms, err)
	}
	if err := c2.SwitchRoom(newRoomID); err != nil {
		t.Fatalf("c2 switch room: %v", err)
	}
	select {
	case sw := <-switched2Ch:
		if sw.Room.RoomID != newRoomID || len(sw.Players) != 1 || sw.Players[0].PlayerID != w1.PlayerID {
			t.Fatalf("unexpected room_switched for c2: %+v", sw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for c2 room_switched")
	}

	// Encrypted chat in new room verifies new per-room AES key was unwrapped cleanly!
	if err := c2.SendChat("secret vip chat"); err != nil {
		t.Fatalf("c2 vip chat: %v", err)
	}
	select {
	case msg := <-chatCh:
		if msg.Text != "secret vip chat" {
			t.Fatalf("unexpected vip chat: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for vip chat")
	}

	// LAN UDP discovery on the exact same port!
	_, portStr, _ := net.SplitHostPort(gw.Addr())
	portNum, _ := strconv.Atoi(portStr)
	found, err := clientcore.DiscoverLANServers(ctx, portNum, 600*time.Millisecond)
	if err != nil || len(found) == 0 {
		t.Fatalf("expected LAN discovery to find server on port %d, got %+v err=%v", portNum, found, err)
	}
	if !found[0].PasswordEnabled || found[0].Players != 2 {
		t.Fatalf("unexpected discovery info: %+v", found[0])
	}

	// Disconnect both -> custom room must be reaped automatically, leaving only Lobby 0
	c2.Disconnect()
	c1.Disconnect()
	time.Sleep(100 * time.Millisecond)
	if remaining := srvCore.GetRoomsResponse().Rooms; len(remaining) != 1 || remaining[0].RoomID != 0 {
		t.Fatalf("expected empty custom room to be reaped, got %+v", remaining)
	}
}

func TestMobileEmbeddedServer(t *testing.T) {
	emb := mobile.NewEmbeddedServer()
	if err := emb.Start("PICO-Host", "127.0.0.1:0", t.TempDir(), "pico123", 8); err != nil {
		t.Fatalf("mobile start: %v", err)
	}
	defer emb.Stop()
	if !emb.IsRunning() || emb.BoundAddr() == "" {
		t.Fatalf("expected running mobile server")
	}
	statusJSON, err := emb.GetStatusJSON()
	if err != nil || len(statusJSON) < 10 {
		t.Fatalf("mobile status json failed: %v", err)
	}
}

func TestClientConfigPersistence(t *testing.T) {
	path := t.TempDir() + "/client_config.json"
	store, err := clientcore.LoadOrCreateProfileStore(path)
	if err != nil || len(store.Profiles) != 1 || store.ActiveProfile().UUID == "" {
		t.Fatalf("create default profile store failed: %+v err=%v", store, err)
	}

	p1 := store.ActiveProfile()
	p1.Name = "SavedAlice"
	p1.LastServerAddr = "192.168.1.99:8080"
	p1.AvatarPlainHash = clientcore.ComputeSHA256([]byte("my-vrm-bytes"))
	p1.AvatarFileName = "Seed-san.vrm"
	store.UpsertProfile(p1)

	p2 := store.CreateProfile("SecondBob")
	if p2.UUID == p1.UUID || p2.Name != "SecondBob" || store.ActiveUUID != p2.UUID {
		t.Fatalf("create second profile failed: p1=%+v p2=%+v", p1, p2)
	}
	if err := clientcore.SaveProfileStore(path, store); err != nil {
		t.Fatalf("save profile store: %v", err)
	}

	reloaded, err := clientcore.LoadOrCreateProfileStore(path)
	if err != nil || len(reloaded.Profiles) != 2 || reloaded.ActiveUUID != p2.UUID {
		t.Fatalf("reload store mismatch: %+v err=%v", reloaded, err)
	}

	if _, ok := reloaded.SelectProfile(p1.UUID); !ok {
		t.Fatal("failed to select p1")
	}
	got1 := reloaded.ActiveProfile()
	if got1.Name != "SavedAlice" || got1.AvatarFileName != "Seed-san.vrm" || got1.LastServerAddr != "192.168.1.99:8080" {
		t.Fatalf("p1 fields mismatch after reload: %+v", got1)
	}

	// Delete p2 and verify only p1 remains
	if !reloaded.DeleteProfile(p2.UUID) || len(reloaded.Profiles) != 1 {
		t.Fatalf("delete p2 failed: %+v", reloaded.Profiles)
	}
	// Deleting last profile auto-creates a fresh usable default profile
	if !reloaded.DeleteProfile(p1.UUID) || len(reloaded.Profiles) != 1 || reloaded.Profiles[0].UUID == p1.UUID {
		t.Fatalf("delete last profile should create fresh default: %+v", reloaded.Profiles)
	}
}

func TestConvergentAvatarDedupAcrossServerRestartAndZeroClientDup(t *testing.T) {
	srvCacheDir := t.TempDir()
	cli1CacheDir := t.TempDir()
	cli2CacheDir := t.TempDir()
	vrmBytes := bytes.Repeat([]byte("GLB-VRM-DEDUP-TEST-DATA-"), 2048)

	startServer := func() (*servercore.Server, *transport.Server, context.CancelFunc) {
		cfg := servercore.DefaultConfig()
		cfg.ListenAddr = "127.0.0.1:0"
		cfg.AvatarCacheDir = srvCacheDir
		cfg.EnableLANDiscovery = false
		srv := servercore.NewServer(cfg)
		gw := transport.NewServer(srv)
		ctx, cancel := context.WithCancel(context.Background())
		if err := gw.Start(ctx); err != nil {
			cancel()
			t.Fatalf("start server: %v", err)
		}
		return srv, gw, cancel
	}

	// Run 1: Upload VRM on first server instance
	srv1, gw1, cancel1 := startServer()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c1 := clientcore.NewClient(clientcore.Callbacks{})
	_ = c1.SetAvatarCacheDir(cli1CacheDir)
	if _, err := c1.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw1.Addr(),
		Name:       "Alice",
		ClientType: protocol.ClientTypeDesktop,
	}); err != nil {
		t.Fatalf("c1 connect run1: %v", err)
	}
	hash1, uploaded1, err := c1.UploadAndAnnounceAvatar(ctx, vrmBytes, "TestModel.vrm")
	if err != nil || !uploaded1 {
		t.Fatalf("first upload expected uploaded=true, got uploaded=%v err=%v", uploaded1, err)
	}
	// Re-upload same model in same session -> MUST hit HEAD cache (uploaded=false) with same hash!
	hash1b, uploaded1b, err := c1.UploadAndAnnounceAvatar(ctx, vrmBytes, "TestModel.vrm")
	if err != nil || uploaded1b || hash1b != hash1 {
		t.Fatalf("same-session reupload should dedup: hash=%s/%s uploaded=%v err=%v", hash1, hash1b, uploaded1b, err)
	}
	c1.Disconnect()
	_ = gw1.Stop(ctx)
	cancel1()

	if cnt, _ := srv1.AvatarStore().Stats(); cnt != 1 {
		t.Fatalf("expected exactly 1 cached file on server after run1, got %d", cnt)
	}

	// Run 2: Brand-new server instance (fresh ephemeral roomKey) reusing the SAME srvCacheDir!
	srv2, gw2, cancel2 := startServer()
	defer func() {
		_ = gw2.Stop(context.Background())
		cancel2()
	}()

	c1b := clientcore.NewClient(clientcore.Callbacks{})
	_ = c1b.SetAvatarCacheDir(cli1CacheDir)
	defer c1b.Disconnect()
	if _, err := c1b.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw2.Addr(),
		Name:       "Alice",
		ClientType: protocol.ClientTypeDesktop,
	}); err != nil {
		t.Fatalf("c1b connect run2: %v", err)
	}
	hash2, uploaded2, err := c1b.UploadAndAnnounceAvatar(ctx, vrmBytes, "TestModel.vrm")
	if err != nil || uploaded2 || hash2 != hash1 {
		t.Fatalf("post-restart upload MUST hit existing server cache: hash1=%s hash2=%s uploaded=%v err=%v", hash1, hash2, uploaded2, err)
	}

	// Verify server STILL has exactly 1 file (no duplicate ciphertexts!)
	if cnt, _ := srv2.AvatarStore().Stats(); cnt != 1 {
		t.Fatalf("expected exactly 1 cached file on server after restart, got %d", cnt)
	}

	// Verify Bob joins and downloads + decrypts cleanly, storing ONLY 1 plaintext file in cli2CacheDir
	c2 := clientcore.NewClient(clientcore.Callbacks{})
	_ = c2.SetAvatarCacheDir(cli2CacheDir)
	defer c2.Disconnect()
	welcome2, err := c2.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw2.Addr(),
		Name:       "Bob",
		ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil || len(welcome2.Players) != 1 {
		t.Fatalf("c2 connect failed: players=%d err=%v", len(welcome2.Players), err)
	}
	aliceState := welcome2.Players[0]
	gotBytes, hit1, err := c2.GetAvatarBytes(ctx, aliceState.AvatarHash, aliceState.AvatarEncrypted, aliceState.AvatarIV)
	if err != nil || hit1 || !bytes.Equal(gotBytes, vrmBytes) {
		t.Fatalf("c2 download/decrypt failed: hit=%v match=%v err=%v", hit1, bytes.Equal(gotBytes, vrmBytes), err)
	}
	// Second fetch by Bob must be an instant local plaintext cache hit (hit=true)
	gotBytes2, hit2, err := c2.GetAvatarBytes(ctx, aliceState.AvatarHash, aliceState.AvatarEncrypted, aliceState.AvatarIV)
	if err != nil || !hit2 || !bytes.Equal(gotBytes2, vrmBytes) {
		t.Fatalf("c2 second fetch should hit local plaintext cache: hit=%v match=%v err=%v", hit2, bytes.Equal(gotBytes2, vrmBytes), err)
	}

	// Verify both client cache dirs contain ONLY 1 file each (plaintext only, zero ciphertext duplicates)
	for label, dir := range map[string]string{"cli1": cli1CacheDir, "cli2": cli2CacheDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", label, err)
		}
		if len(entries) != 1 {
			t.Fatalf("expected exactly 1 file in %s cache dir, got %d", label, len(entries))
		}
	}
}

func TestEmbeddedServerZeroDuplicateAvatarCache(t *testing.T) {
	srvDiskDir := t.TempDir()
	hostClientDir := t.TempDir()
	remoteClientDir := t.TempDir()
	thirdClientDir := t.TempDir()

	hostAvatarCh := make(chan protocol.AvatarUpdatedData, 8)
	host := clientcore.NewClient(clientcore.Callbacks{
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) {
			hostAvatarCh <- ev
		},
	})
	if err := host.SetAvatarCacheDir(hostClientDir); err != nil {
		t.Fatalf("set host cache dir: %v", err)
	}
	if err := host.AvatarCache().EnableConvergentIndex(); err != nil {
		t.Fatalf("enable convergent index: %v", err)
	}

	// Spin up an embedded server wired to host's AvatarCache
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = srvDiskDir
	cfg.EnableLANDiscovery = false
	srv := servercore.NewServer(cfg)
	srv.SetAvatarPlainProvider(host.AvatarCache())
	srv.AvatarStore().PurgeCoveredByPlainProvider()
	host.AvatarCache().SetOnBlobIndexed(func(blobHash string) {
		srv.AvatarStore().RemoveCachedBlob(blobHash)
	})

	gw := transport.NewServer(srv)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start embedded gw: %v", err)
	}
	defer func() {
		host.AvatarCache().SetOnBlobIndexed(nil)
		_ = gw.Stop(context.Background())
	}()

	// 1. Host connects & uploads model A -> MUST skip PUT (uploaded=false) & keep 0 files in server dir
	if _, err := host.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "HostPlayer",
		ClientType: protocol.ClientTypeDesktop,
	}); err != nil {
		t.Fatalf("host connect: %v", err)
	}
	defer host.Disconnect()

	vrmA := bytes.Repeat([]byte("HOST-MODEL-A-ZERO-DUP-"), 1024)
	hashA, uploadedA, err := host.UploadAndAnnounceAvatar(ctx, vrmA, "ModelA.vrm")
	if err != nil {
		t.Fatalf("host upload A: %v", err)
	}
	if uploadedA {
		t.Fatal("expected host upload A to hit local plaintext provider without HTTP PUT")
	}
	if diskCnt, _ := srv.AvatarStore().Stats(); diskCnt != 0 {
		t.Fatalf("expected 0 ciphertext files on embedded server after host upload, got %d", diskCnt)
	}
	select {
	case ev := <-hostAvatarCh:
		if ev.AvatarHash != hashA {
			t.Fatalf("expected avatarA event, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for host avatarA broadcast")
	}

	// 2. Remote client B connects and downloads model A served straight from host plaintext
	cliB := clientcore.NewClient(clientcore.Callbacks{})
	_ = cliB.SetAvatarCacheDir(remoteClientDir)
	defer cliB.Disconnect()
	welcomeB, err := cliB.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "RemoteB",
		ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil || len(welcomeB.Players) != 1 {
		t.Fatalf("cliB connect: players=%d err=%v", len(welcomeB.Players), err)
	}
	gotA, _, err := cliB.GetAvatarBytes(ctx, hashA, welcomeB.Players[0].AvatarEncrypted, welcomeB.Players[0].AvatarIV)
	if err != nil || !bytes.Equal(gotA, vrmA) {
		t.Fatalf("cliB download A from host plaintext provider failed: match=%v err=%v", bytes.Equal(gotA, vrmA), err)
	}

	// 3. Remote client B uploads model B -> temporarily cached on server disk (1 file)
	vrmB := bytes.Repeat([]byte("REMOTE-MODEL-B-PAYLOAD-"), 1024)
	hashB, uploadedB, err := cliB.UploadAndAnnounceAvatar(ctx, vrmB, "ModelB.vrm")
	if err != nil || !uploadedB {
		t.Fatalf("cliB upload B: uploaded=%v err=%v", uploadedB, err)
	}
	if diskCnt, _ := srv.AvatarStore().Stats(); diskCnt != 1 {
		t.Fatalf("expected 1 ciphertext file on embedded server after remote upload B, got %d", diskCnt)
	}

	// 4. Wait for avatar_updated broadcast for B, then host downloads/decrypts B -> embedded server auto-purges duplicate!
	var evB protocol.AvatarUpdatedData
	select {
	case evB = <-hostAvatarCh:
		if evB.AvatarHash != hashB {
			t.Fatalf("expected avatarB event (%s), got %+v", hashB, evB)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cliB avatar_updated broadcast")
	}
	gotBByHost, _, err := host.GetAvatarBytes(ctx, evB.AvatarHash, evB.Encrypted, evB.IV)
	if err != nil || !bytes.Equal(gotBByHost, vrmB) {
		t.Fatalf("host download B failed: match=%v err=%v", bytes.Equal(gotBByHost, vrmB), err)
	}
	if diskCnt, _ := srv.AvatarStore().Stats(); diskCnt != 0 {
		t.Fatalf("expected embedded server disk cache to auto-purge back to 0 files once host cached B, got %d", diskCnt)
	}

	// 5. Third client C joins and can still download model B seamlessly via host's convergent provider!
	cliC := clientcore.NewClient(clientcore.Callbacks{})
	_ = cliC.SetAvatarCacheDir(thirdClientDir)
	defer cliC.Disconnect()
	if _, err := cliC.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "RemoteC",
		ClientType: protocol.ClientTypeDesktop,
	}); err != nil {
		t.Fatalf("cliC connect: %v", err)
	}
	gotBByC, _, err := cliC.GetAvatarBytes(ctx, evB.AvatarHash, evB.Encrypted, evB.IV)
	if err != nil || !bytes.Equal(gotBByC, vrmB) {
		t.Fatalf("cliC download B via host provider failed: match=%v err=%v", bytes.Equal(gotBByC, vrmB), err)
	}
}

func TestModelLibraryCRUDAndNeverDeletesSourceFile(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "client_config.json")
	clientCacheDir := filepath.Join(tmp, "client_avatars")
	embSrvDir := filepath.Join(tmp, "embedded_server_avatars")

	// User's original VRM stored outside client cache
	sourceDir := filepath.Join(tmp, "UserVRMFolder")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatalf("mkdir source: %v", err)
	}
	sourcePath := filepath.Join(sourceDir, "MyCoolAvatar.vrm")
	vrmBytes := bytes.Repeat([]byte("USER-ORIGINAL-VRM-FILE-"), 1024)
	if err := os.WriteFile(sourcePath, vrmBytes, 0o644); err != nil {
		t.Fatalf("write source vrm: %v", err)
	}
	plainHash := clientcore.ComputeSHA256(vrmBytes)

	store, err := clientcore.LoadOrCreateProfileStore(cfgPath)
	if err != nil {
		t.Fatalf("load store: %v", err)
	}
	saved := store.UpsertModel(clientcore.SavedModel{
		FileName:   "MyCoolAvatar.vrm",
		SourcePath: sourcePath,
		PlainHash:  plainHash,
		FileSize:   int64(len(vrmBytes)),
	})
	if saved.Alias != "MyCoolAvatar" || len(store.Models) != 1 {
		t.Fatalf("unexpected default alias or count: %+v", saved)
	}

	// Rename alias
	renamed, ok := store.RenameModel(saved.ID, "我的常用主形象")
	if !ok || renamed.Alias != "我的常用主形象" {
		t.Fatalf("rename model failed: ok=%v m=%+v", ok, renamed)
	}

	// Bind to active profile and persist
	active := store.ActiveProfile()
	active.AvatarModelID = saved.ID
	active.AvatarPlainHash = saved.PlainHash
	active.AvatarFileName = saved.FileName
	store.UpsertProfile(active)
	if err := clientcore.SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("save store: %v", err)
	}

	reloaded, err := clientcore.LoadOrCreateProfileStore(cfgPath)
	if err != nil || len(reloaded.Models) != 1 || reloaded.Models[0].Alias != "我的常用主形象" {
		t.Fatalf("reload models mismatch: %+v err=%v", reloaded.Models, err)
	}

	// Verify uploading via external sourcePath keeps 0 files in client_avatars AND 0 files in embedded server
	host := clientcore.NewClient(clientcore.Callbacks{})
	_ = host.SetAvatarCacheDir(clientCacheDir)
	host.AvatarCache().RegisterExternalPath(plainHash, sourcePath)
	_ = host.AvatarCache().EnableConvergentIndex()

	srvCfg := servercore.DefaultConfig()
	srvCfg.ListenAddr = "127.0.0.1:0"
	srvCfg.AvatarCacheDir = embSrvDir
	srvCfg.EnableLANDiscovery = false
	srv := servercore.NewServer(srvCfg)
	srv.SetAvatarPlainProvider(host.AvatarCache())

	gw := transport.NewServer(srv)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start gw: %v", err)
	}
	defer gw.Stop(context.Background())

	if _, err := host.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "LibHost",
		ClientType: protocol.ClientTypeDesktop,
	}); err != nil {
		t.Fatalf("host connect: %v", err)
	}
	defer host.Disconnect()

	readBytes, err := host.AvatarCache().ReadPlainByPathOrHash(plainHash, sourcePath)
	if err != nil || !bytes.Equal(readBytes, vrmBytes) {
		t.Fatalf("read plain by path failed: %v", err)
	}
	if _, uploaded, err := host.UploadAndAnnounceAvatar(ctx, readBytes, "MyCoolAvatar.vrm"); err != nil || uploaded {
		t.Fatalf("expected instant zero-dup upload using external sourcePath, uploaded=%v err=%v", uploaded, err)
	}
	if entries, _ := os.ReadDir(clientCacheDir); len(entries) != 0 {
		t.Fatalf("expected 0 duplicate copies in client_avatars when sourcePath is valid, got %d", len(entries))
	}
	if cnt, _ := srv.AvatarStore().Stats(); cnt != 0 {
		t.Fatalf("expected 0 duplicate ciphertexts in embedded server, got %d", cnt)
	}

	// Remove from model library -> clears metadata & profile binding, NEVER deletes sourcePath!
	removed, ok := reloaded.RemoveModel(saved.ID)
	if !ok || len(reloaded.Models) != 0 || removed.SourcePath != sourcePath {
		t.Fatalf("remove model failed: ok=%v len=%d", ok, len(reloaded.Models))
	}
	if p := reloaded.ActiveProfile(); p.AvatarModelID != "" || p.AvatarPlainHash != "" {
		t.Fatalf("expected profile avatar reference cleared on model remove, got %+v", p)
	}
	if _, statErr := os.Stat(sourcePath); statErr != nil {
		t.Fatalf("CRITICAL: original VRM file on disk must NOT be deleted when removing from library: %v", statErr)
	}
}

func TestSavedServerListPersistence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "client_config.json")

	// Fresh config should seed 1 default local server entry
	store, err := clientcore.LoadOrCreateProfileStore(cfgPath)
	if err != nil || len(store.Servers) != 1 || store.Servers[0].Host != "127.0.0.1" || store.Servers[0].Port != 25545 {
		t.Fatalf("expected seeded default server, got %+v err=%v", store.Servers, err)
	}
	defaultID := store.Servers[0].ID

	// Add a second server
	added := store.UpsertServer(clientcore.SavedServer{
		Name: "宿舍联机服",
		Host: "192.168.1.88",
		Port: 26666,
	})
	if added.ID == "" || added.ID == defaultID || len(store.Servers) != 2 {
		t.Fatalf("add server failed: added=%+v servers=%+v", added, store.Servers)
	}

	// Edit the second server
	edited := store.UpsertServer(clientcore.SavedServer{
		ID:   added.ID,
		Name: "VR 活动室",
		Host: "192.168.1.99",
		Port: 25545,
	})
	if edited.Name != "VR 活动室" || edited.Host != "192.168.1.99" || edited.Port != 25545 {
		t.Fatalf("edit server failed: %+v", edited)
	}
	if err := clientcore.SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("save server list: %v", err)
	}

	// Reload and confirm persistence
	reloaded, err := clientcore.LoadOrCreateProfileStore(cfgPath)
	if err != nil || len(reloaded.Servers) != 2 || reloaded.Servers[1].Name != "VR 活动室" || reloaded.Servers[1].Host != "192.168.1.99" {
		t.Fatalf("reload server list mismatch: %+v err=%v", reloaded.Servers, err)
	}

	// Delete both servers -> must remain empty after reload (not forced back)
	if !reloaded.DeleteServer(defaultID) || !reloaded.DeleteServer(added.ID) || len(reloaded.Servers) != 0 {
		t.Fatalf("delete servers failed: %+v", reloaded.Servers)
	}
	if err := clientcore.SaveProfileStore(cfgPath, reloaded); err != nil {
		t.Fatalf("save empty server list: %v", err)
	}
	reloadedEmpty, err := clientcore.LoadOrCreateProfileStore(cfgPath)
	if err != nil || len(reloadedEmpty.Servers) != 0 {
		t.Fatalf("expected empty server list to persist, got %+v err=%v", reloadedEmpty.Servers, err)
	}
}

func TestSeatingAssignmentSwitchAndLayoutUpdate(t *testing.T) {
	cfg := servercore.DefaultConfig()
	if cfg.MaxPlayers != 7 {
		t.Fatalf("expected default server MaxPlayers=7, got %d", cfg.MaxPlayers)
	}
	if emb := clientcore.DefaultEmbeddedServerConfig(); emb.MaxPlayers != 7 {
		t.Fatalf("expected default embedded server MaxPlayers=7, got %d", emb.MaxPlayers)
	}

	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = t.TempDir()
	cfg.EnableLANDiscovery = false
	srv := servercore.NewServer(cfg)
	gw := transport.NewServer(srv)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start server: %v", err)
	}
	defer gw.Stop(context.Background())

	seatCh1 := make(chan protocol.SeatUpdatedData, 4)
	layoutCh1 := make(chan protocol.RoomLayoutUpdatedData, 4)
	roleCh1 := make(chan protocol.PlayerRoleUpdatedData, 4)
	errCh1 := make(chan protocol.ErrorData, 4)
	c1 := clientcore.NewClient(clientcore.Callbacks{
		OnSeatUpdated:       func(ev protocol.SeatUpdatedData) { seatCh1 <- ev },
		OnRoomLayoutUpdated: func(ev protocol.RoomLayoutUpdatedData) { layoutCh1 <- ev },
		OnPlayerRoleUpdated: func(ev protocol.PlayerRoleUpdatedData) { roleCh1 <- ev },
		OnServerError:       func(ev protocol.ErrorData) { errCh1 <- ev },
	})
	_ = c1.SetAvatarCacheDir(t.TempDir())
	defer c1.Disconnect()

	errCh2 := make(chan protocol.ErrorData, 4)
	c2 := clientcore.NewClient(clientcore.Callbacks{
		OnServerError: func(ev protocol.ErrorData) { errCh2 <- ev },
	})
	_ = c2.SetAvatarCacheDir(t.TempDir())
	defer c2.Disconnect()

	w1, err := c1.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "SeatAlice",
		ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil {
		t.Fatalf("c1 connect: %v", err)
	}
	if w1.SeatIndex != 1 || math.Abs(float64(w1.SpawnTransform.Pos[0])+1.125) > 1e-3 {
		t.Fatalf("expected c1 at Round seat #1 (-1.125,0,0), got seat=#%d tf=%+v", w1.SeatIndex, w1.SpawnTransform)
	}

	w2, err := c2.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "SeatBob",
		ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil {
		t.Fatalf("c2 connect: %v", err)
	}
	if w2.SeatIndex != 2 || math.Abs(float64(w2.SpawnTransform.Pos[0])-1.125) > 1e-3 {
		t.Fatalf("expected c2 at Round seat #2 (+1.125,0,0), got seat=#%d tf=%+v", w2.SeatIndex, w2.SpawnTransform)
	}

	// Disconnect c2 -> seat #2 becomes available; next client reuses seat #2
	c2.Disconnect()
	time.Sleep(80 * time.Millisecond)

	c2b := clientcore.NewClient(clientcore.Callbacks{
		OnServerError: func(ev protocol.ErrorData) { errCh2 <- ev },
	})
	_ = c2b.SetAvatarCacheDir(t.TempDir())
	defer c2b.Disconnect()
	w2b, err := c2b.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "SeatCharlie",
		ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil || w2b.SeatIndex != 2 {
		t.Fatalf("expected vacated seat #2 reused, got seat=#%d err=%v", w2b.SeatIndex, err)
	}

	// c2b cannot move onto occupied seat #1 -> receives SEAT_SELECT_FAILED
	if err := c2b.SelectSeat(1); err != nil {
		t.Fatalf("send select seat 1: %v", err)
	}
	select {
	case srvErr := <-errCh2:
		if srvErr.Code != "SEAT_SELECT_FAILED" {
			t.Fatalf("expected SEAT_SELECT_FAILED, got %+v", srvErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for occupied seat rejection")
	}

	// c1 moves to empty seat #5 -> c1 moves and broadcast updates seat index + position
	if err := c1.SelectSeat(5); err != nil {
		t.Fatalf("c1 select seat 5: %v", err)
	}
	select {
	case ev := <-seatCh1:
		if ev.PlayerID != w1.PlayerID || ev.SeatIndex != 5 || c1.SeatIndex() != 5 {
			t.Fatalf("unexpected seat_updated event: %+v clientSeat=%d", ev, c1.SeatIndex())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for seat_updated")
	}

	// Non-admin c1 cannot change room layout -> must receive FORBIDDEN
	if c1.IsAdmin() {
		t.Fatal("expected c1 not to be admin initially")
	}
	if err := c1.UpdateRoomLayout(protocol.RoomLayoutSideBySide); err != nil {
		t.Fatalf("send non-admin room layout update: %v", err)
	}
	select {
	case srvErr := <-errCh1:
		if srvErr.Code != "FORBIDDEN" {
			t.Fatalf("expected FORBIDDEN for non-admin layout update, got %+v", srvErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for non-admin FORBIDDEN error")
	}

	// Grant admin to c1 live -> receives player_role_updated and can switch layout
	if !srv.SetAdmin(w1.UUID, true) {
		t.Fatal("srv.SetAdmin failed")
	}
	select {
	case roleEv := <-roleCh1:
		if !roleEv.IsAdmin || !c1.IsAdmin() {
			t.Fatalf("expected c1 to become admin, ev=%+v isAdmin=%v", roleEv, c1.IsAdmin())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for player_role_updated")
	}

	// Switch layout to Side by side (1) -> all seats recomputed
	if err := c1.UpdateRoomLayout(protocol.RoomLayoutSideBySide); err != nil {
		t.Fatalf("update room layout: %v", err)
	}
	select {
	case ev := <-layoutCh1:
		if ev.LayoutType != protocol.RoomLayoutSideBySide || len(ev.Seats) != 2 {
			t.Fatalf("unexpected layout update: %+v", ev)
		}
		if math.Abs(float64(c1.SpawnTransform().Pos[0])-1.92) > 1e-3 {
			t.Fatalf("expected c1 at seat #5 in Side by side (x=1.92), got %+v", c1.SpawnTransform())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for room_layout_updated")
	}

	// Switch back to Round with custom radius (2.4m) -> verifies configurable roundRadius broadcast & seat recompute
	customRadius := float32(2.4)
	if err := c1.UpdateRoomLayoutWithRadius(protocol.RoomLayoutRound, &customRadius); err != nil {
		t.Fatalf("update room layout with custom radius: %v", err)
	}
	select {
	case ev := <-layoutCh1:
		if ev.LayoutType != protocol.RoomLayoutRound || math.Abs(float64(ev.RoundRadius)-2.4) > 1e-4 {
			t.Fatalf("expected Round radius 2.4, got %+v", ev)
		}
		if math.Abs(float64(c1.SpawnTransform().Pos[0])-1.697056) > 1e-2 {
			t.Fatalf("expected c1 at seat #5 with radius 2.4 (~1.697m), got %+v", c1.SpawnTransform())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for custom radius room_layout_updated")
	}

	// Revoke admin from c1 live -> subsequent layout switch is forbidden again
	if !srv.SetAdmin(w1.UUID, false) {
		t.Fatal("srv.SetAdmin revoke failed")
	}
	select {
	case roleEv := <-roleCh1:
		if roleEv.IsAdmin || c1.IsAdmin() {
			t.Fatalf("expected c1 admin revoked, ev=%+v isAdmin=%v", roleEv, c1.IsAdmin())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for admin revoke event")
	}
	if err := c1.UpdateRoomLayout(protocol.RoomLayoutRound); err != nil {
		t.Fatalf("send revoked layout update: %v", err)
	}
	select {
	case srvErr := <-errCh1:
		if srvErr.Code != "FORBIDDEN" {
			t.Fatalf("expected FORBIDDEN after admin revoke, got %+v", srvErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for FORBIDDEN after admin revoke")
	}
}
