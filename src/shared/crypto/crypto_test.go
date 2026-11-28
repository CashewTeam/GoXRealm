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

func TestConvergentAvatarEncryptionDeterministicAcrossRoomKeys(t *testing.T) {
	roomKeyA, _ := GenerateRandomKey()
	roomKeyB, _ := GenerateRandomKey()
	vrmPlain := bytes.Repeat([]byte("VRM-MODEL-PAYLOAD-"), 512)

	ctA, plainHashA, metaA, err := EncryptAvatarConvergent(vrmPlain, roomKeyA)
	if err != nil {
		t.Fatalf("encrypt A: %v", err)
	}
	ctB, plainHashB, metaB, err := EncryptAvatarConvergent(vrmPlain, roomKeyB)
	if err != nil {
		t.Fatalf("encrypt B: %v", err)
	}
	if !bytes.Equal(ctA, ctB) {
		t.Fatal("expected identical convergent ciphertext across distinct room keys")
	}
	if plainHashA != plainHashB {
		t.Fatalf("plain hash mismatch: %s vs %s", plainHashA, plainHashB)
	}
	if bytes.Equal(ctA, vrmPlain) {
		t.Fatal("ciphertext must not equal plaintext")
	}

	// Unseal with wrong room key must fail
	if _, _, _, err := UnsealConvergentAvatarPlainHash(roomKeyB, metaA); err == nil {
		t.Fatal("expected unseal with wrong room key to fail")
	}

	// Unseal with matching room key and decrypt
	plainSum, gotHash, ok, err := UnsealConvergentAvatarPlainHash(roomKeyB, metaB)
	if err != nil || !ok || gotHash != plainHashB {
		t.Fatalf("unseal B failed: ok=%v hash=%s err=%v", ok, gotHash, err)
	}
	decrypted, err := DecryptAvatarConvergent(plainSum, ctA)
	if err != nil || !bytes.Equal(decrypted, vrmPlain) {
		t.Fatalf("decrypt convergent failed: err=%v", err)
	}

	// Verify ConvergentCiphertextFromPlain matches EncryptAvatarConvergent
	plainHex, blobHex, ctC, err := ConvergentCiphertextFromPlain(vrmPlain)
	if err != nil || plainHex != plainHashA || !bytes.Equal(ctC, ctA) || len(blobHex) != 64 {
		t.Fatalf("ConvergentCiphertextFromPlain mismatch: plain=%s/%s blob=%s err=%v", plainHex, plainHashA, blobHex, err)
	}
}
