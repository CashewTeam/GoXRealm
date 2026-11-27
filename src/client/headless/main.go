package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/shared/protocol"
)

func main() {
	serverAddr := flag.String("server", "127.0.0.1:25545", "target VRMLanServer address (host:port)")
	botCount := flag.Int("bots", 1, "number of concurrent headless bots to spawn")
	namePrefix := flag.String("name", "AI-Bot", "display name prefix for bots")
	password := flag.String("password", "", "optional room password")
	roomID := flag.Uint("room", 0, "room ID to join (0 = Public Lobby)")
	vrmPath := flag.String("vrm", "", "optional .vrm file path for bots to upload and wear")
	radius := flag.Float64("radius", 3.5, "walking orbit radius in meters")
	flag.Parse()

	var vrmBytes []byte
	var vrmFileName string
	if *vrmPath != "" {
		b, err := os.ReadFile(*vrmPath)
		if err != nil {
			log.Fatalf("read vrm %s: %v", *vrmPath, err)
		}
		vrmBytes = b
		vrmFileName = filepath.Base(*vrmPath)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\nStopping headless bots...")
		cancel()
	}()

	var wg sync.WaitGroup
	for i := 0; i < *botCount; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			runBot(ctx, idx, *serverAddr, fmt.Sprintf("%s-%d", *namePrefix, idx+1), *password, uint32(*roomID), *radius, vrmBytes, vrmFileName)
		}(i)
		time.Sleep(100 * time.Millisecond)
	}
	wg.Wait()
}

func runBot(ctx context.Context, idx int, serverAddr, name, password string, roomID uint32, radius float64, vrmBytes []byte, vrmFileName string) {
	var cli *clientcore.Client
	cli = clientcore.NewClient(clientcore.Callbacks{
		OnChat: func(msg protocol.ChatBroadcastData) {
			if msg.PlayerID == cli.PlayerID() {
				return
			}
			fmt.Printf("[%s] heard chat from %s: %s\n", name, msg.Name, msg.Text)
			if idx == 0 {
				_ = cli.SendChat(fmt.Sprintf("收到 %s 的消息！", msg.Name))
			}
		},
		OnDisconnected: func(err error) {
			fmt.Printf("[%s] disconnected: %v\n", name, err)
		},
	})
	defer cli.Disconnect()

	welcome, err := cli.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: serverAddr,
		Name:       name,
		ClientType: protocol.ClientTypeHeadless,
		RoomID:     roomID,
		Password:   password,
	})
	if err != nil {
		log.Printf("[%s] connect failed: %v", name, err)
		return
	}
	fmt.Printf("[%s] joined room #%d (%s) as player #%d (encrypted=%v)\n",
		name, welcome.Room.RoomID, welcome.Room.Name, welcome.PlayerID, cli.IsEncrypted())

	if len(vrmBytes) > 0 {
		hash, uploaded, err := cli.UploadAndAnnounceAvatar(ctx, vrmBytes, vrmFileName)
		if err != nil {
			log.Printf("[%s] avatar upload failed: %v", name, err)
		} else {
			fmt.Printf("[%s] avatar ready: %s (uploaded=%v)\n", name, hash[:12], uploaded)
		}
	}

	ticker := time.NewTicker(50 * time.Millisecond) // 20Hz smooth walk loop
	defer ticker.Stop()

	phaseOffset := float64(idx) * (2 * math.Pi / 5.0)
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			t := now.Sub(start).Seconds()*0.7 + phaseOffset
			x := float32(math.Cos(t) * radius)
			z := float32(math.Sin(t) * radius)
			// Tangent direction along circle
			yaw := math.Atan2(-math.Sin(t), math.Cos(t))
			half := yaw / 2.0
			tf := protocol.Transform{
				Pos: [3]float32{x, 0, z},
				Rot: [4]float32{0, float32(math.Sin(half)), 0, float32(math.Cos(half))},
			}
			_ = cli.SendTransform(tf)
		}
	}
}
