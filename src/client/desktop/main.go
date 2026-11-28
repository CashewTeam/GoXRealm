package main

import (
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"

	"github.com/egoist/mygo"
)

//go:embed all:frontend/dist
var frontendDist embed.FS

// DesktopBridge exposes the local loopback bridge address via MyGo IPC as well.
type DesktopBridge struct {
	addr string
}

func (d DesktopBridge) BridgeAddr() string {
	return d.addr
}

func main() {
	devURL := flag.String("dev-url", os.Getenv("VRM_CLIENT_DEV_URL"), "optional Vite dev server URL (e.g. http://localhost:5173)")
	cfgPath := flag.String("config", "client_config.json", "path to local client profile config file")
	botCfgPath := flag.String("bot-config", "bot_config.json", "path to independent Bot automation config file")
	startBot := flag.Bool("bot", false, "start this desktop window in Bot / AI Agent hosting mode")
	apiAddr := flag.String("api-addr", "", "override Bot automation HTTP/WS/MCP listen address for this window")
	autoServer := flag.String("auto-server", "", "optional server address to connect automatically on launch")
	autoPassword := flag.String("auto-password", "", "optional password for -auto-server")
	autoRoom := flag.Uint("auto-room", 0, "optional room ID for -auto-server")
	flag.Parse()

	var autoConn *botAutoConnect
	if *autoServer != "" {
		autoConn = &botAutoConnect{
			ServerAddr: *autoServer,
			Password:   *autoPassword,
			RoomID:     uint32(*autoRoom),
		}
	}

	bridge := newLocalBridge(bridgeOptions{
		ConfigPath:      *cfgPath,
		BotConfigPath:   *botCfgPath,
		StartInBotMode:  *startBot,
		APIAddrOverride: *apiAddr,
		AutoConnect:     autoConn,
	})
	bridgeAddr, err := bridge.Start()
	if err != nil {
		log.Fatalf("start local bridge failed: %v", err)
	}
	defer bridge.Stop()

	mygo.Bind(DesktopBridge{addr: bridgeAddr})

	targetURL := fmt.Sprintf("/?bridge=%s", url.QueryEscape(bridgeAddr))
	if *devURL != "" {
		targetURL = fmt.Sprintf("%s/?bridge=%s", *devURL, url.QueryEscape(bridgeAddr))
	} else {
		sub, err := fs.Sub(frontendDist, "frontend/dist")
		if err != nil {
			log.Fatalf("embed frontend dist failed: %v", err)
		}
		mygo.SetFrontend(sub)
	}

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "VRMLanClient (Desktop Prototype)",
			Width:           1280,
			Height:          800,
			MinWidth:        900,
			MinHeight:       600,
			BackgroundColor: "#0e1118",
			URL:             targetURL,
			Page: mygo.PageOptions{
				BackgroundThrottling: mygo.ThrottlingOff,
				Autoplay:             mygo.AutoplayAllow,
			},
		})
		if win != nil {
			bridge.SetWindow(win)
			if page := win.Page(); page != nil {
				page.SetPermissionHandler(func(req mygo.PermissionRequest) bool {
					for _, perm := range req.Permissions {
						if perm == mygo.PermissionMicrophone || perm == mygo.PermissionCamera {
							return true
						}
					}
					return true
				})
			}
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
