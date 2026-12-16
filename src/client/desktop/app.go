//go:build !headless_bridge

package desktop

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/url"

	"github.com/egoist/mygo"

	"vrmlanserver/src/shared/appicon"
	"vrmlanserver/src/shared/apppath"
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

type AutoConnectOptions struct {
	ServerAddr string `json:"serverAddr"`
	Password   string `json:"password,omitempty"`
	RoomID     uint32 `json:"roomId"`
}

type LaunchOptions struct {
	DevURL          string
	ConfigPath      string
	BotConfigPath   string
	BotEdition      bool
	APIAddrOverride string
	AutoConnect     *AutoConnectOptions
}

// Run starts either the standalone Desktop client ("desktop" edition) or standalone AI Bot client ("bot" edition).
func Run(opts LaunchOptions) error {
	edition := "desktop"
	winTitle := "GoXRealm"
	if opts.BotEdition {
		edition = "bot"
		winTitle = "GoXRealm Bot (AI Agent)"
	}

	defaultCfgName := "client_config.json"
	if opts.BotEdition {
		defaultCfgName = "bot_client_config.json"
	}
	cfgPath := apppath.ConfigPath(opts.ConfigPath, defaultCfgName)
	botCfgPath := apppath.ConfigPath(opts.BotConfigPath, "bot_config.json")

	var autoConn *botAutoConnect
	if opts.AutoConnect != nil && opts.AutoConnect.ServerAddr != "" {
		autoConn = &botAutoConnect{
			ServerAddr: opts.AutoConnect.ServerAddr,
			Password:   opts.AutoConnect.Password,
			RoomID:     opts.AutoConnect.RoomID,
		}
	}

	bridge := newLocalBridge(bridgeOptions{
		ConfigPath:      cfgPath,
		BotConfigPath:   botCfgPath,
		Edition:         edition,
		StartInBotMode:  opts.BotEdition,
		APIAddrOverride: opts.APIAddrOverride,
		AutoConnect:     autoConn,
	})
	bridgeAddr, err := bridge.Start()
	if err != nil {
		return fmt.Errorf("start local bridge failed: %w", err)
	}
	defer bridge.Stop()

	mygo.Bind(DesktopBridge{addr: bridgeAddr})

	targetURL := fmt.Sprintf("/?bridge=%s", url.QueryEscape(bridgeAddr))
	if opts.DevURL != "" {
		targetURL = fmt.Sprintf("%s/?bridge=%s", opts.DevURL, url.QueryEscape(bridgeAddr))
	} else {
		sub, err := fs.Sub(frontendDist, "frontend/dist")
		if err != nil {
			return fmt.Errorf("embed frontend dist failed: %w", err)
		}
		mygo.SetFrontend(sub)
	}

	mygo.App.SetName(winTitle)
	mygo.App.OnBeforeQuit(func(_ *mygo.QuitEvent) {
		bridge.releaseNativePointerLock(false)
	})
	mygo.App.OnWillQuit(func(_ *mygo.QuitEvent) {
		bridge.releaseNativePointerLock(false)
	})

	mygo.App.WhenReady(func() {
		_ = mygo.App.Dock.SetIcon(appicon.PNG)
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           winTitle,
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
			_ = win.SetIcon(appicon.PNG)
			bridge.SetFilePicker(&mygoFilePicker{win: win})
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
		} else {
			log.Printf("warning: mygo.NewWindow returned nil")
		}
	})

	return mygo.App.Run()
}

type mygoFilePicker struct {
	win *mygo.Window
}

func (p *mygoFilePicker) PickVRMFiles(title string, multiple bool) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:   p.win,
		Title:    title,
		Multiple: multiple,
		Filters: []mygo.FileFilter{
			{Name: "VRM 模型 (*.vrm)", Extensions: []string{"vrm"}},
		},
	})
}
