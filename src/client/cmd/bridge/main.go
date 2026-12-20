package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"vrmlanserver/src/client/desktop"
)

// Set by the desktop build overlay. Standalone bridges have no defaults.
var serverListKey, serverListData string

func packagedServers() ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(serverListKey)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(serverListData)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nil, data, nil)
}

func main() {
	listenAddr := flag.String("listen", "127.0.0.1:0", "loopback HTTP/WS listen address")
	cfgPath := flag.String("config", "client_config.json", "path to local client profile config file")
	botCfgPath := flag.String("bot-config", "bot_config.json", "path to bot config file")
	edition := flag.String("edition", "sidecar", "bridge runtime edition (sidecar or bot)")
	botMode := flag.Bool("bot", false, "start with AI Bot gateway enabled")
	apiAddr := flag.String("api-addr", "", "override Bot automation HTTP/WS/MCP listen address")
	initialName := flag.String("initial-name", "", "nickname for a new profile store only")
	publicPath := flag.String("public-servers", "", "optional path to packaged public server list")
	serverAddr := flag.String("server", "", "optional target VRMLanServer address to connect automatically on launch")
	password := flag.String("password", "", "optional room password for -server")
	roomID := flag.Uint("room", 0, "optional room ID for -server")
	token := flag.String("token", "", "optional auth token (random 32-hex generated if empty)")
	exitOnStdinEOF := flag.Bool("exit-on-stdin-eof", true, "exit gracefully when stdin closes (anti-zombie)")
	flag.Parse()

	var publicServers []byte
	if *publicPath != "" {
		data, err := os.ReadFile(*publicPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot read public server list:", err)
			os.Exit(1)
		}
		publicServers = data
	} else if serverListData != "" && !*botMode && !strings.EqualFold(*edition, "bot") {
		data, err := packagedServers()
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot decrypt packaged public server list")
			os.Exit(1)
		}
		publicServers = data
	}

	var autoConn *desktop.SidecarAutoConnect
	if *serverAddr != "" {
		autoConn = &desktop.SidecarAutoConnect{
			ServerAddr: *serverAddr,
			Password:   *password,
			RoomID:     uint32(*roomID),
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := desktop.RunSidecar(ctx, desktop.SidecarOptions{
		PublicServersJSON: string(publicServers),
		InitialName:       *initialName,
		ListenAddr:        *listenAddr,
		ConfigPath:        *cfgPath,
		BotConfigPath:     *botCfgPath,
		Edition:           *edition,
		StartInBotMode:    *botMode,
		APIAddrOverride:   *apiAddr,
		AutoConnect:       autoConn,
		Token:             *token,
		ExitOnStdinEOF:    *exitOnStdinEOF,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "vrm-bridge failed: %v\n", err)
		os.Exit(1)
	}
}
