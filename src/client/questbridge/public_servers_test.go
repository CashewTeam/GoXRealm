package questbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"vrmlanserver/src/client/desktop"
	"vrmlanserver/src/client/mobile"
	"vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

// Exercise both Android bridges against the same password-protected social server.
func TestPublicServerAnnouncements(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg := core.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.EnableLANDiscovery = false
	cfg.AvatarCacheDir, cfg.WorldCacheDir, cfg.CoverCacheDir = t.TempDir(), t.TempDir(), t.TempDir()
	cfg.RoomPassword = "public-test-password"
	notice := protocol.Announcement{Enabled: true, Title: "Welcome", Content: "First"}
	cfg.Announcement = notice
	srv := core.NewServer(cfg)
	gateway := transport.NewServer(srv)
	if err := gateway.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer gateway.Stop(context.Background())
	_, port, _ := net.SplitHostPort(gateway.Addr())
	raw := fmt.Sprintf(`[{"ip":"127.0.0.1","port":%s,"password":"%s"}]`, port, cfg.RoomPassword)

	hub := mobile.NewMobileHub()
	defer hub.Close()
	hub.SetIdentity(protocol.NewUUIDv4(), "Pico", "")
	if err := hub.SetPublicServersJSON(raw); err != nil {
		t.Fatal(err)
	}
	syncServers := func(entries string) {
		if err := hub.SyncServersJSON(entries, false, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	syncServers("[]")
	ready, err := StartWithProfile(t.TempDir(), raw, "初次见面 Quest")
	if err != nil {
		t.Fatal(err)
	}
	defer Stop()
	var hs desktop.SidecarHandshake
	if err := json.Unmarshal([]byte(ready), &hs); err != nil {
		t.Fatal(err)
	}

	check := func(want *protocol.Announcement) string {
		t.Helper()
		for ctx.Err() == nil {
			req, err := http.NewRequestWithContext(ctx, "GET", "http://"+hs.Addr+"/bridge/connections", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-Bridge-Token", hs.Token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			var id string
			matches := true
			for _, snapshot := range []string{string(data), hub.GetConnectionsJSON()} {
				if strings.Contains(snapshot, cfg.RoomPassword) {
					t.Fatal("public password leaked")
				}
				var view struct {
					Connections []struct {
						ID, State    string
						Announcement *protocol.Announcement
					}
				}
				if err := json.Unmarshal([]byte(snapshot), &view); err != nil {
					t.Fatal(err)
				}
				if len(view.Connections) != 1 {
					matches = false
					break
				}
				conn := view.Connections[0]
				if conn.State != "connected" || (conn.Announcement == nil) != (want == nil) || (want != nil && *conn.Announcement != *want) {
					matches = false
					break
				}
				if id != "" && conn.ID != id {
					t.Fatal("inconsistent public IDs")
				}
				id = conn.ID
			}
			if matches {
				return id
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("did not receive expected announcement on both clients")
		return ""
	}
	id := check(&notice)
	players := srv.ListSocialPlayers()
	if len(players) != 2 || (players[0].Name != "初次见面 Quest" && players[1].Name != "初次见面 Quest") {
		t.Fatal("first public connection did not use the chosen nickname")
	}
	// Opting out must preserve the active connection, including live updates.
	disabled := fmt.Sprintf(`["%s"]`, id)
	if err := hub.SyncServersWithPreferencesJSON("[]", disabled, false, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hub.GetConnectionsJSON(), `"autoConnect":false`) {
		t.Fatal("PICO did not apply the opt-out")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://"+hs.Addr+"/bridge/servers/"+id, strings.NewReader(`{"autoConnect":false}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Bridge-Token", hs.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Quest opt-out failed: %d", resp.StatusCode)
	}
	notice.Content = "Changed"
	srv.SetAnnouncement(notice)
	check(&notice)
	notice.Enabled = false
	srv.SetAnnouncement(notice)
	check(nil)
	if err := hub.DisconnectServer(id); err != nil {
		t.Fatal(err)
	}
	if err := hub.SyncServersWithPreferencesJSON("[]", disabled, false, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hub.GetConnectionsJSON(), `"state":"disconnected"`) {
		t.Fatal("unexpected reconnect")
	}
	// Switching auto-connect back on must clear a previous manual disconnect.
	syncServers("[]")
	check(nil)
	syncServers(fmt.Sprintf(`[{"id":"personal","address":"%s","autoConnect":false}]`, gateway.Addr()))
	if strings.Contains(hub.GetConnectionsJSON(), id) || !strings.Contains(hub.GetConnectionsJSON(), "personal") {
		t.Fatal("personal server should take precedence")
	}
}
