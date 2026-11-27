package main

import (
	"flag"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	cfgPath := flag.String("config", "config.json", "path to server config file")
	noAutoStart := flag.Bool("no-autostart", false, "do not start server automatically on launch")
	flag.Parse()

	ctrl, err := NewServerController(*cfgPath)
	if err != nil {
		log.Fatalf("init server controller failed: %v", err)
	}
	defer ctrl.Close()

	app := NewServerApp(ctrl)

	if !*noAutoStart {
		_ = ctrl.Start()
	}

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "VRMLanServer · 服务端管理台",
			Width:           980,
			Height:          680,
			MinWidth:        760,
			MinHeight:       540,
			BackgroundColor: "#0d1117",
			Content:         ui.View(app.View),
		})
		if win != nil {
			ctrl.SetOnChange(func() {
				win.Invalidate()
			})
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
