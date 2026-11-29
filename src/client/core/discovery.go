package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"

	"vrmlanserver/src/shared/protocol"
)

// DiscoverLANServers broadcasts VRM_LAN_DISCOVER_V1 on UDP to the target port (default 25545)
// and returns all unique responding VRMLanServer instances within timeout.
func DiscoverLANServers(ctx context.Context, port int, timeout time.Duration) ([]protocol.DiscoveryInfo, error) {
	if port <= 0 {
		port = 25545
	}
	if timeout <= 0 {
		timeout = 1200 * time.Millisecond
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	probe := []byte(protocol.DiscoveryProbeMagic)
	// Broadcast on LAN (global + active IPv4 subnet directed broadcasts) AND probe localhost.
	for _, target := range lanBroadcastTargets(port) {
		_, _ = conn.WriteToUDP(probe, target)
	}

	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetReadDeadline(deadline)

	seen := make(map[string]struct{})
	var results []protocol.DiscoveryInfo
	buf := make([]byte, 1024)

	for {
		select {
		case <-ctx.Done():
			return results, nil
		default:
		}
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				break
			}
			break
		}
		var info protocol.DiscoveryInfo
		if err := json.Unmarshal(buf[:n], &info); err != nil || info.Port <= 0 {
			continue
		}
		info.Host = remoteAddr.IP.String()
		key := fmt.Sprintf("%s:%d", info.Host, info.Port)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		results = append(results, info)
	}

	return results, nil
}

func lanBroadcastTargets(port int) []*net.UDPAddr {
	seen := make(map[string]struct{}, 8)
	targets := make([]*net.UDPAddr, 0, 8)
	addIP := func(ip net.IP) {
		ip4 := ip.To4()
		if ip4 == nil {
			return
		}
		key := ip4.String()
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, &net.UDPAddr{IP: ip4, Port: port})
	}

	addIP(net.IPv4bcast)
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagBroadcast == 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				ipNet, ok := addr.(*net.IPNet)
				if !ok {
					continue
				}
				ip4 := ipNet.IP.To4()
				if ip4 == nil || len(ipNet.Mask) != 4 {
					continue
				}
				bcast := make(net.IP, 4)
				for i := 0; i < 4; i++ {
					bcast[i] = ip4[i] | ^ipNet.Mask[i]
				}
				addIP(bcast)
			}
		}
	}
	addIP(net.IPv4(127, 0, 0, 1))
	return targets
}
