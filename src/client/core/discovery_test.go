package core

import "testing"

func TestLanBroadcastTargetsContainsGlobalAndLoopback(t *testing.T) {
	targets := lanBroadcastTargets(25545)
	if len(targets) < 2 {
		t.Fatalf("expected at least global broadcast and loopback targets, got %d", len(targets))
	}

	seen := make(map[string]int, len(targets))
	for _, addr := range targets {
		if addr.Port != 25545 {
			t.Fatalf("unexpected port %d in target %v", addr.Port, addr)
		}
		seen[addr.IP.String()]++
		if seen[addr.IP.String()] > 1 {
			t.Fatalf("duplicate broadcast target %s", addr.IP.String())
		}
	}
	if seen["255.255.255.255"] != 1 {
		t.Fatalf("missing global broadcast 255.255.255.255 in %+v", targets)
	}
	if seen["127.0.0.1"] != 1 {
		t.Fatalf("missing loopback target 127.0.0.1 in %+v", targets)
	}
}
