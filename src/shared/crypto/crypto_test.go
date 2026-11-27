package crypto

import (
	"bytes"
	"testing"

	"vrmlanserver/src/shared/protocol"
)

func TestECDHKeyExchangeAndBoxEncryption(t *testing.T) {
	sPriv, sPub, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("server keygen: %v", err)
	}
	cPriv, cPub, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("client keygen: %v", err)
	}

	password := "mc-style-secret-123"
	auth := ComputeRoomAuth(password, cPub)
	if !VerifyRoomAuth(password, cPub, auth) {
		t.Fatal("valid room auth rejected")
	}
	if VerifyRoomAuth("wrong-password", cPub, auth) {
		t.Fatal("invalid password accepted")
	}

	sKey, err := DeriveSessionKey(sPriv, cPub, password)
	if err != nil {
		t.Fatalf("server derive: %v", err)
	}
	cKey, err := DeriveSessionKey(cPriv, sPub, password)
	if err != nil {
		t.Fatalf("client derive: %v", err)
	}
	if !bytes.Equal(sKey, cKey) {
		t.Fatal("derived session keys do not match")
	}

	// Wrong password derives a completely different session key
	wrongKey, _ := DeriveSessionKey(cPriv, sPub, "wrong")
	if bytes.Equal(sKey, wrongKey) {
		t.Fatal("wrong password should not derive same key")
	}

	roomKey, err := GenerateRandomKey()
	if err != nil {
		t.Fatalf("room key: %v", err)
	}
	wrapped, err := SealBox(sKey, roomKey)
	if err != nil {
		t.Fatalf("seal room key: %v", err)
	}
	unwrapped, err := OpenBox(cKey, wrapped)
	if err != nil || !bytes.Equal(roomKey, unwrapped) {
		t.Fatalf("open room key failed: err=%v", err)
	}

	// Voice binary frame deterministic nonce encryption/decryption
	hdr := protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVoice,
		Flags:    protocol.FlagVoicePCM16 | protocol.FlagEncrypted,
		PlayerID: 42,
		SeqNum:   100,
	}
	nonce := BinaryFrameNonce(hdr)
	plainVoice := bytes.Repeat([]byte{0x12, 0x34}, 320)
	ct, err := EncryptWithNonce(roomKey, nonce[:], plainVoice)
	if err != nil {
		t.Fatalf("encrypt voice: %v", err)
	}
	if bytes.Equal(ct, plainVoice) {
		t.Fatal("voice ciphertext equals plaintext")
	}
	pt, err := DecryptWithNonce(roomKey, nonce[:], ct)
	if err != nil || !bytes.Equal(pt, plainVoice) {
		t.Fatalf("decrypt voice failed: err=%v", err)
	}
}
