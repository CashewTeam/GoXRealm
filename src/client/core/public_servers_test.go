package core

import (
	"fmt"
	"testing"
)

func TestPublicServerAddresses(t *testing.T) {
	servers, err := ParsePublicServers(`[
        {"ip":" Play.Example.com ", "port":25545},
        {"ip":"play.example.com", "port":25545},
        {"ip":"play.example.com", "port":25546},
        {"ip":"192.0.2.10", "port":25545},
        {"ip":"2001:db8::1", "port":25545}
    ]`)
	if err != nil || len(servers) != 4 {
		t.Fatalf("unexpected server count %d: %v", len(servers), err)
	}
	if servers[0].Host != "play.example.com" || servers[0].ID == servers[1].ID ||
		servers[2].Host != "192.0.2.10" || servers[3].Host != "2001:db8::1" {
		t.Fatal("failed to normalize server host or preserve distinct ports")
	}

	for _, invalid := range []string{"", "256.1.1.1", "https://play.example.com", "play.example.com:25545", "play.example.com/a", "-bad.example", "bad..example"} {
		raw := fmt.Sprintf(`[{"ip":%q,"port":25545}]`, invalid)
		if _, err := ParsePublicServers(raw); err == nil {
			t.Errorf("accepted invalid host %q", invalid)
		}
	}
}
