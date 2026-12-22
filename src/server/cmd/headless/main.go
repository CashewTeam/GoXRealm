package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"vrmlanserver/src/server/builtinworlds"
	"vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
)

func main() {
	cfgPath := flag.String("config", "config.json", "path to server config file")
	addrFlag := flag.String("addr", "", "override listen address (e.g. :25545)")
	flag.Parse()

	cfg, err := core.LoadOrCreateConfig(*cfgPath)
	if err != nil {
		log.Fatalf("load config failed: %v", err)
	}
	if *addrFlag != "" {
		cfg.ListenAddr = *addrFlag
	}
	// Standalone headless server supports USDZ world hosting and persistent rooms.
	cfg.EnableUSDWorlds = true
	cfg.ResolveRelativePaths(*cfgPath)

	coreSrv := core.NewStandaloneServer(cfg)
	subID, evCh := coreSrv.SubscribeEvents()
	defer coreSrv.UnsubscribeEvents(subID)

	go func() {
		for ev := range evCh {
			fmt.Printf("[%s] [%s] [%s] %s\n",
				ev.Timestamp.Format("15:04:05"),
				ev.Level,
				ev.Category,
				ev.Message,
			)
		}
	}()

	builtinDir := builtinworlds.DefaultExtractRoot(cfg.WorldCacheDir)
	if prepared, bErr := builtinworlds.RegisterAll(coreSrv, builtinDir, cfg.MaxPlayers); bErr != nil {
		log.Printf("register built-in worlds warning: %v", bErr)
	} else {
		fmt.Printf("Built-in 3D worlds ready (%d):", len(prepared))
		for _, w := range prepared {
			fmt.Printf(" %s[%s]", w.DisplayName, w.WorldID)
		}
		fmt.Println()
	}

	gw := transport.NewServer(coreSrv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := gw.Start(ctx); err != nil {
		log.Fatalf("start server failed: %v", err)
	}

	fmt.Printf("=== %s (%s) ===\n", cfg.ServerName, core.ServerVersion)
	fmt.Printf("Listening on %s (single-port HTTP + WebSocket)\n", gw.Addr())
	fmt.Println("Endpoints active: /ws, /api/v1/health, /api/v1/rooms, /api/v1/presence (Social/DM/Presence/Room ready)")
	printLocalAddresses(gw.Addr())
	fmt.Println("Press Ctrl+C to stop.")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	fmt.Println("\nShutting down server...")
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := gw.Stop(stopCtx); err != nil {
		log.Printf("shutdown warning: %v", err)
	}
}

func printLocalAddresses(boundAddr string) {
	_, port, err := net.SplitHostPort(boundAddr)
	if err != nil {
		return
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				if ip4 := ipNet.IP.To4(); ip4 != nil {
					fmt.Printf("  LAN address: %s:%s\n", ip4.String(), port)
				}
			}
		}
	}
}
