package main

import (
	"flag"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"vrmlanserver/src/shared/appicon"
	"vrmlanserver/src/shared/apppath"
)

func main() {
	cfgPath := flag.String("config", "", "path to server config file (default: config.json, or macOS Application Support in .app bundle)")
	noAutoStart := flag.Bool("no-autostart", false, "do not start server automatically on launch")
	flag.Parse()

	resolvedCfgPath := apppath.ConfigPath(*cfgPath, "config.json")
	ctrl, err := NewServerController(resolvedCfgPath)
	if err != nil {
		log.Fatalf("init server controller failed: %v", err)
	}
	defer ctrl.Close()

	app := NewServerApp(ctrl)

	if !*noAutoStart {
		_ = ctrl.Start()
	}

	mygo.App.SetName("GoXRealm Server")

	mygo.App.WhenReady(func() {
		_ = mygo.App.Dock.SetIcon(appicon.PNG)
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "GoXRealm Server · 服务端管理台",
			Width:           980,
			Height:          680,
			MinWidth:        760,
			MinHeight:       540,
			BackgroundColor: "#0d1117",
			Content:         ui.View(app.View),
		})
		if win != nil {
			_ = win.SetIcon(appicon.PNG)
			ctrl.SetOnChange(func() {
				win.Invalidate()
			})
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
