package desktop

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func TestIsValidVMCPacket(t *testing.T) {
	validBundle := append([]byte("#bundle\x00"), make([]byte, 16)...)
	validMsg := []byte("/VMC/Ext/Bone/Pos\x00\x00\x00,s\x00\x00Head\x00\x00\x00\x00")
	if !isValidVMCPacket(validBundle) {
		t.Fatal("expected OSC #bundle to be valid")
	}
	if !isValidVMCPacket(validMsg) {
		t.Fatal("expected /VMC/ message to be valid")
	}
	if isValidVMCPacket([]byte("SHORT")) {
		t.Fatal("expected short packet to be rejected")
	}
	if isValidVMCPacket([]byte("/OTHER/Address/Message")) {
		t.Fatal("expected non-VMC OSC packet to be rejected")
	}
}

func TestBotVMCReceiverLoopbackUDP(t *testing.T) {
	pktCh := make(chan []byte, 4)
	rx := newBotVMCReceiver(func(raw []byte) {
		pktCh <- raw
	})

	boundAddr, err := rx.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start UDP VMC failed: %v", err)
	}
	defer rx.Stop()

	conn, err := net.Dial("udp", boundAddr)
	if err != nil {
		t.Fatalf("dial udp failed: %v", err)
	}
	defer conn.Close()

	// Garbage packet should be dropped silently
	if _, err := conn.Write([]byte("NOT_AN_OSC_PACKET_1234")); err != nil {
		t.Fatal(err)
	}

	validPkt := []byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x08/VMC/Ok\x00")
	if _, err := conn.Write(validPkt); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-pktCh:
		if !bytes.Equal(got, validPkt) {
			t.Fatalf("received %x, want %x", got, validPkt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for valid UDP VMC packet")
	}
}
