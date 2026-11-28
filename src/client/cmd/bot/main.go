package main

import (
	"flag"
	"log"
	"os"

	"vrmlanserver/src/client/desktop"
)

func main() {
	devURL := flag.String("dev-url", os.Getenv("VRM_CLIENT_DEV_URL"), "optional Vite dev server URL (e.g. http://localhost:5173)")
	cfgPath := flag.String("config", "bot_client_config.json", "path to isolated Bot client profile config file")
	botCfgPath := flag.String("bot-config", "bot_config.json", "path to Bot automation & MCP config file")
	apiAddr := flag.String("api-addr", "", "override Bot automation HTTP/WS/MCP listen address")
	serverAddr := flag.String("server", "", "optional target VRMLanServer address to connect automatically on launch")
	password := flag.String("password", "", "optional room password for -server")
	roomID := flag.Uint("room", 0, "optional room ID for -server")
	flag.Parse()

	var autoConn *desktop.AutoConnectOptions
	if *serverAddr != "" {
		autoConn = &desktop.AutoConnectOptions{
			ServerAddr: *serverAddr,
			Password:   *password,
			RoomID:     uint32(*roomID),
		}
	}

	if err := desktop.Run(desktop.LaunchOptions{
		DevURL:          *devURL,
		ConfigPath:      *cfgPath,
		BotConfigPath:   *botCfgPath,
		BotEdition:      true,
		APIAddrOverride: *apiAddr,
		AutoConnect:     autoConn,
	}); err != nil {
		log.Fatal(err)
	}
}
