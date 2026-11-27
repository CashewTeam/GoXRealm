// Package mobile provides a gomobile-bind-compatible facade over VRMLanServer
// so Android / PICO XR apps can host a local LAN server directly in-process:
//
//	gomobile bind -target=android -o vrmlanserver.aar ./src/server/mobile
//
// Exported methods deliberately restrict parameter and return types to those
// supported by gomobile (primitives, string, error, and simple interfaces).
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
)

// EventListener receives server debug logs on the host platform (Java/Kotlin/C#).
type EventListener interface {
	OnLog(level string, category string, message string)
}

// EmbeddedServer wraps core.Server + transport.Server for Android / PICO embedding.
type EmbeddedServer struct {
	mu       sync.Mutex
	coreSrv  *core.Server
	gw       *transport.Server
	cancel   context.CancelFunc
	subID    uint64
	running  bool
	listener EventListener
}

func NewEmbeddedServer() *EmbeddedServer {
	return &EmbeddedServer{}
}

func (e *EmbeddedServer) SetEventListener(l EventListener) {
	e.mu.Lock()
	e.listener = l
	e.mu.Unlock()
}

// Start launches the single-port HTTP + WebSocket server inside the host mobile app.
// Pass listenAddr such as ":25545", cacheDir as the app's private cache directory,
// and an optional roomPassword (empty string disables password auth).
func (e *EmbeddedServer) Start(serverName, listenAddr, cacheDir, roomPassword string, maxPlayers int) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	cfg := core.DefaultConfig()
	if serverName != "" {
		cfg.ServerName = serverName
	}
	if listenAddr != "" {
		cfg.ListenAddr = listenAddr
	}
	if cacheDir != "" {
		cfg.AvatarCacheDir = cacheDir
	}
	if maxPlayers > 0 {
		cfg.MaxPlayers = maxPlayers
	}
	cfg.RoomPassword = roomPassword

	coreSrv := core.NewServer(cfg)
	subID, evCh := coreSrv.SubscribeEvents()
	gw := transport.NewServer(coreSrv)

	ctx, cancel := context.WithCancel(context.Background())
	if err := gw.Start(ctx); err != nil {
		cancel()
		coreSrv.UnsubscribeEvents(subID)
		return err
	}

	e.mu.Lock()
	e.coreSrv = coreSrv
	e.gw = gw
	e.cancel = cancel
	e.subID = subID
	e.running = true
	e.mu.Unlock()

	go func() {
		for ev := range evCh {
			e.mu.Lock()
			l := e.listener
			e.mu.Unlock()
			if l != nil {
				l.OnLog(string(ev.Level), ev.Category, ev.Message)
			}
		}
	}()
	return nil
}

// Stop gracefully shuts down the embedded server.
func (e *EmbeddedServer) Stop() error {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return nil
	}
	gw := e.gw
	coreSrv := e.coreSrv
	subID := e.subID
	cancel := e.cancel
	e.running = false
	e.gw = nil
	e.coreSrv = nil
	e.cancel = nil
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if gw != nil {
		ctx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		err = gw.Stop(ctx)
		stopCancel()
	}
	if coreSrv != nil {
		coreSrv.UnsubscribeEvents(subID)
	}
	return err
}

func (e *EmbeddedServer) IsRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

func (e *EmbeddedServer) BoundAddr() string {
	e.mu.Lock()
	gw := e.gw
	e.mu.Unlock()
	if gw == nil {
		return ""
	}
	return gw.Addr()
}

// GetStatusJSON returns the current server status & rooms snapshot serialized as JSON.
func (e *EmbeddedServer) GetStatusJSON() (string, error) {
	e.mu.Lock()
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if coreSrv == nil {
		return "", errors.New("server is not running")
	}
	payload := map[string]any{
		"status": coreSrv.GetStatus(),
		"rooms":  coreSrv.ListRooms(),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
