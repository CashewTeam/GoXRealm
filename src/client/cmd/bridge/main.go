package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"vrmlanserver/src/client/desktop"
)

func main() {
	listenAddr := flag.String("listen", "127.0.0.1:0", "loopback HTTP/WS listen address")
	cfgPath := flag.String("config", "client_config.json", "path to local client profile config file")
	botCfgPath := flag.String("bot-config", "bot_config.json", "path to bot config file")
	token := flag.String("token", "", "optional auth token (random 32-hex generated if empty)")
	exitOnStdinEOF := flag.Bool("exit-on-stdin-eof", true, "exit gracefully when stdin closes (anti-zombie)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := desktop.RunSidecar(ctx, desktop.SidecarOptions{
		ListenAddr:     *listenAddr,
		ConfigPath:     *cfgPath,
		BotConfigPath:  *botCfgPath,
		Token:          *token,
		ExitOnStdinEOF: *exitOnStdinEOF,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "vrm-bridge failed: %v\n", err)
		os.Exit(1)
	}
}
