package core

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestDMStorePersistenceAckReadAndCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dm_history.json")

	ownerA := "11111111-1111-4111-8111-111111111111"
	ownerB := "99999999-9999-4999-8999-999999999999"
	peer1 := "22222222-2222-4222-8222-222222222222"
	peer2 := "33333333-3333-4333-8333-333333333333"

	store := NewDMStore(path)

	// Incoming unread messages from peer1 & peer2
	_, err := store.Append(ownerA, DMRecord{
		MessageID: "m1",
		PeerUUID:  peer1,
		FromUUID:  peer1,
		FromName:  "Alice",
		Text:      "hi 1",
		Timestamp: 1000,
		Outgoing:  false,
		Delivered: true,
	}, "Alice", true)
	if err != nil {
		t.Fatalf("Append m1 failed: %v", err)
	}

	_, err = store.Append(ownerA, DMRecord{
		MessageID: "m2",
		PeerUUID:  peer2,
		FromUUID:  peer2,
		FromName:  "Bob",
		Text:      "hi bob",
		Timestamp: 2000,
		Outgoing:  false,
		Delivered: true,
	}, "Bob", true)
	if err != nil {
		t.Fatalf("Append m2 failed: %v", err)
	}

	// Outgoing message to peer1 + ack update (offline error, then delivered in another send)
	_, err = store.Append(ownerA, DMRecord{
		ClientMsgID: "c1",
		PeerUUID:    peer1,
		FromUUID:    ownerA,
		FromName:    "Me",
		Text:        "reply offline",
		Timestamp:   3000,
		Outgoing:    true,
		Delivered:   false,
	}, "Alice", false)
	if err != nil {
		t.Fatalf("Append c1 failed: %v", err)
	}
	updated, matched := store.UpdateAck(ownerA, peer1, "c1", "srv-c1", false, "offline")
	if !matched || updated.Delivered || updated.Error != "offline" || updated.MessageID != "srv-c1" {
		t.Fatalf("unexpected UpdateAck result: matched=%v rec=%+v", matched, updated)
	}

	// Multi-owner isolation check
	_, _ = store.Append(ownerB, DMRecord{
		MessageID: "ob1",
		PeerUUID:  peer1,
		FromUUID:  peer1,
		FromName:  "Alice",
		Text:      "other owner",
		Timestamp: 1500,
		Outgoing:  false,
		Delivered: true,
	}, "Alice", true)

	convs := store.Conversations(ownerA)
	if len(convs) != 2 || convs[0].PeerUUID != peer1 || convs[0].UnreadCount != 1 {
		t.Fatalf("unexpected conversations before read: %+v", convs)
	}

	store.MarkRead(ownerA, peer1)
	convsAfter := store.Conversations(ownerA)
	if convsAfter[0].UnreadCount != 0 || convsAfter[1].UnreadCount != 1 {
		t.Fatalf("expected peer1 unread=0 peer2 unread=1, got %+v", convsAfter)
	}

	// Verify 200 messages/peer cap
	for i := 0; i < 210; i++ {
		_, _ = store.Append(ownerA, DMRecord{
			MessageID: fmt.Sprintf("cap-%d", i),
			PeerUUID:  peer2,
			FromUUID:  peer2,
			FromName:  "Bob",
			Text:      fmt.Sprintf("msg-%d", i),
			Timestamp: int64(4000 + i),
			Outgoing:  false,
			Delivered: true,
		}, "Bob", false)
	}

	// Reload from disk across simulated client restart
	reloaded := NewDMStore(path)
	hist1 := reloaded.History(ownerA, peer1)
	if len(hist1) != 2 || hist1[1].Error != "offline" {
		t.Fatalf("reloaded hist1 mismatch: %+v", hist1)
	}
	hist2 := reloaded.History(ownerA, peer2)
	if len(hist2) != maxDMRecordsPerPeer || hist2[0].Text != "msg-10" || hist2[len(hist2)-1].Text != "msg-209" {
		t.Fatalf("expected capped 200 msgs starting msg-10 ending msg-209, got len=%d first=%+v", len(hist2), hist2[0])
	}
	histB := reloaded.History(ownerB, peer1)
	if len(histB) != 1 || histB[0].Text != "other owner" {
		t.Fatalf("ownerB isolation broken: %+v", histB)
	}
}
