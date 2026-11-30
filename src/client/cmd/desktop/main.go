package main

import (
	"flag"
	"log"
	"os"

	"vrmlanserver/src/client/desktop"
)

func main() {
	devURL := flag.String("dev-url", os.Getenv("VRM_CLIENT_DEV_URL"), "optional Vite dev server URL (e.g. http://localhost:5173)")
	cfgPath := flag.String("config", "", "path to local client profile config file (default: client_config.json, or macOS Application Support in .app bundle)")
	flag.Parse()

	if err := desktop.Run(desktop.LaunchOptions{
		DevURL:     *devURL,
		ConfigPath: *cfgPath,
		BotEdition: false,
	}); err != nil {
		log.Fatal(err)
	}
}
