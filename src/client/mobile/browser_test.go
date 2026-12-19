package mobile_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vrmlanserver/src/client/mobile"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func TestMobileClientAndHubBrowserSync(t *testing.T) {
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = t.TempDir()
	cfg.EnableLANDiscovery = false
	srv := servercore.NewServer(cfg)
	gw := transport.NewServer(srv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gw.Stop(stopCtx)
		stopCancel()
	}()

	// 1. MobileClient sends navigate -> MobileHub in same room receives OnBrowserState
	l1 := newTestListener()
	m1 := mobile.NewMobileClient()
	m1.SetListener(l1)
	_ = m1.SetCacheDir(t.TempDir())
	defer m1.Disconnect()

	if _, err := m1.Connect(gw.Addr(), "", "PicoClient", "", "", 0, 5000); err != nil {
		t.Fatalf("m1 Connect: %v", err)
	}

	hubCh := make(chan protocol.BrowserStateData, 8)
	hl := &browserHubListener{testHubListener: newTestHubListener(), browserCh: hubCh}
	hub := mobile.NewMobileHub()
	defer hub.Close()
	hub.SetListener(hl)
	tmpHub := t.TempDir()
	cacheHub := filepath.Join(tmpHub, "cache")
	_ = os.MkdirAll(cacheHub, 0o755)
	_ = hub.SetDataDir(tmpHub, cacheHub)
	hub.SetIdentity("33333333-3333-4333-8333-333333333333", "PicoHub", "")

	if _, err := hub.JoinServerRoomJSON("", 0, gw.Addr(), "", 5000); err != nil {
		t.Fatalf("hub JoinServerRoomJSON: %v", err)
	}

	navJSON, _ := json.Marshal(protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionNavigate,
		URL:         "https://www.bilibili.com/video/BV1xx411c7mD",
		Title:       "Mobile Test",
		HasVideo:    true,
		Playing:     true,
		PositionSec: 8.5,
		DurationSec: 120.0,
	})
	if err := m1.SendBrowserControl(string(navJSON)); err != nil {
		t.Fatalf("m1 SendBrowserControl: %v", err)
	}

	select {
	case st := <-l1.browserStateCh:
		if !st.Active || st.URL != "https://www.bilibili.com/video/BV1xx411c7mD" {
			t.Fatalf("m1 unexpected browser_state: %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 OnBrowserState")
	}

	select {
	case st := <-hubCh:
		if !st.Active || st.URL != "https://www.bilibili.com/video/BV1xx411c7mD" || st.ControllerName != "PicoClient" {
			t.Fatalf("hub unexpected browser_state: %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for hub OnBrowserState")
	}

	// 2. MobileHub sends pause -> takes over control and broadcasts back to MobileClient
	pauseJSON, _ := json.Marshal(protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionPause,
		HasVideo:    true,
		PositionSec: 19.0,
		DurationSec: 120.0,
	})
	if err := hub.SendBrowserControl(string(pauseJSON)); err != nil {
		t.Fatalf("hub SendBrowserControl: %v", err)
	}

	select {
	case st := <-l1.browserStateCh:
		if st.Playing || st.ControllerName != "PicoHub" || st.PositionSec != 19.0 {
			t.Fatalf("m1 unexpected pause takeover state: %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for m1 pause takeover OnBrowserState")
	}
}

type browserHubListener struct {
	*testHubListener
	browserCh chan protocol.BrowserStateData
}

func (l *browserHubListener) OnBrowserState(stateJSON string) {
	var st protocol.BrowserStateData
	if json.Unmarshal([]byte(stateJSON), &st) == nil {
		l.browserCh <- st
	}
}
