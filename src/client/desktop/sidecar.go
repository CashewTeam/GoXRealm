package desktop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	clientcore "vrmlanserver/src/client/core"
)

// SidecarAutoConnect defines an optional target VRMLanServer to join automatically after Sidecar boot.
type SidecarAutoConnect struct {
	ServerAddr string
	Password   string
	RoomID     uint32
}

// SidecarOptions configures the headless vrm-bridge Sidecar runner for external engines (e.g. Godot 4).
type SidecarOptions struct {
	PublicServersJSON string
	InitialName       string
	ListenAddr        string
	ConfigPath        string
	BotConfigPath     string
	Edition           string
	StartInBotMode    bool
	APIAddrOverride   string
	AutoConnect       *SidecarAutoConnect
	Token             string
	DisableAuth       bool
	ExitOnStdinEOF    bool
	Stdout            io.Writer
	Stdin             io.Reader
}

// SidecarHandshake is written as a single JSON line to stdout once the loopback HTTP/WS bridge is listening.
type SidecarHandshake struct {
	Addr  string `json:"addr"`
	Token string `json:"token,omitempty"`
	PID   int    `json:"pid"`
}

func generateSidecarToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// RunSidecar starts localBridge in headless mode, prints a single-line JSON handshake to stdout,
// and runs until ctx is canceled or stdin reaches EOF (when ExitOnStdinEOF is enabled).
func RunSidecar(ctx context.Context, opts SidecarOptions) error {
	listenAddr := strings.TrimSpace(opts.ListenAddr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	cfgPath := strings.TrimSpace(opts.ConfigPath)
	if cfgPath == "" {
		cfgPath = "client_config.json"
	}
	botCfgPath := strings.TrimSpace(opts.BotConfigPath)
	if botCfgPath == "" {
		botCfgPath = "bot_config.json"
	}

	token := strings.TrimSpace(opts.Token)
	if !opts.DisableAuth && token == "" {
		var err error
		token, err = generateSidecarToken()
		if err != nil {
			return fmt.Errorf("generate sidecar token: %w", err)
		}
	}
	if opts.DisableAuth {
		token = ""
	}

	edition := strings.TrimSpace(opts.Edition)
	if edition == "" {
		edition = "sidecar"
	}
	var autoConn *botAutoConnect
	if opts.AutoConnect != nil && strings.TrimSpace(opts.AutoConnect.ServerAddr) != "" {
		autoConn = &botAutoConnect{
			ServerAddr: strings.TrimSpace(opts.AutoConnect.ServerAddr),
			Password:   opts.AutoConnect.Password,
			RoomID:     opts.AutoConnect.RoomID,
		}
	}

	defaults, err := clientcore.ParsePublicServers(opts.PublicServersJSON)
	if err != nil {
		return err
	}
	// Persist the selected name before the manager starts any auto-connects.
	// Quest and packaged servers do not need an extra localhost connection.
	localDefault := edition != "quest" && len(defaults) == 0
	if !localDefault || opts.InitialName != "" {
		if _, err := clientcore.LoadOrCreateProfileStoreWithDefaults(cfgPath, opts.InitialName, localDefault); err != nil {
			return err
		}
	}
	bridge := newLocalBridge(bridgeOptions{
		PublicServers:   defaults,
		ConfigPath:      cfgPath,
		BotConfigPath:   botCfgPath,
		Edition:         edition,
		StartInBotMode:  opts.StartInBotMode || strings.EqualFold(edition, "bot"),
		APIAddrOverride: strings.TrimSpace(opts.APIAddrOverride),
		AutoConnect:     autoConn,
		ListenAddr:      listenAddr,
		AuthToken:       token,
	})
	addr, err := bridge.Start()
	if err != nil {
		return fmt.Errorf("start headless bridge: %w", err)
	}
	defer bridge.Stop()

	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}

	handshakeBytes, err := json.Marshal(SidecarHandshake{
		Addr:  addr,
		Token: token,
		PID:   os.Getpid(),
	})
	if err != nil {
		return fmt.Errorf("marshal handshake: %w", err)
	}
	if _, err := fmt.Fprintf(stdout, "%s\n", handshakeBytes); err != nil {
		return fmt.Errorf("write handshake: %w", err)
	}

	stdinEOF := make(chan struct{})
	if opts.ExitOnStdinEOF {
		go func() {
			_, _ = io.Copy(io.Discard, stdin)
			close(stdinEOF)
		}()
	}

	select {
	case <-ctx.Done():
	case <-stdinEOF:
	}
	return nil
}
