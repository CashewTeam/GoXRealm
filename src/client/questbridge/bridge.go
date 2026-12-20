// Package questbridge hosts the existing authenticated Godot HTTP/WS bridge
// inside the app process. gomobile exposes the startup and shutdown methods to Kotlin.
package questbridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/client/desktop"
)

var host struct {
	sync.Mutex
	cancel    context.CancelFunc
	done      chan error
	handshake string
}

// RunSidecar writes exactly one JSON line after it has bound the listener.
type handshakeWriter chan string

func (w handshakeWriter) Write(p []byte) (int, error) {
	w <- strings.TrimSpace(string(p))
	return len(p), nil
}

func Start(dataDir string) (string, error) {
	return StartWithPublicServers(dataDir, "")
}

func StartWithPublicServers(dataDir, serversJSON string) (string, error) {
	host.Lock()
	defer host.Unlock()
	if host.cancel != nil {
		return host.handshake, nil
	}
	if !filepath.IsAbs(dataDir) {
		return "", errors.New("quest bridge requires an absolute app data directory")
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "bridge_cache", "client_avatars"), 0700); err != nil {
		return "", err
	}
	// A fresh headset has no standalone server at localhost. The embedded
	// server registers itself when the user starts it from the Worlds tab.
	configPath := filepath.Join(dataDir, "client_config.json")
	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
		if err := clientcore.SaveProfileStore(configPath, clientcore.ClientProfileStore{ConfigVersion: 2}); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}

	ctx, cancel := context.WithCancel(context.Background())
	ready := make(handshakeWriter, 1)
	done := make(chan error, 1)
	go func() {
		done <- desktop.RunSidecar(ctx, desktop.SidecarOptions{
			PublicServersJSON: serversJSON,
			Edition:           "quest",
			ListenAddr:        "127.0.0.1:0",
			ConfigPath:        configPath,
			BotConfigPath:     filepath.Join(dataDir, "bot_config.json"),
			Stdout:            ready,
		})
	}()
	select {
	case handshake := <-ready:
		host.cancel = cancel
		host.done = done
		host.handshake = handshake
		return handshake, nil
	case err := <-done:
		cancel()
		return "", err
	}
}

func Stop() {
	host.Lock()
	defer host.Unlock()
	if host.cancel == nil {
		return
	}
	host.cancel()
	<-host.done
	host.cancel = nil
	host.done = nil
	host.handshake = ""
}
