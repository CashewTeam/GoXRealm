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
	// Broadcast on LAN AND probe localhost so servers running on the same machine respond reliably.
	_, _ = conn.WriteToUDP(probe, &net.UDPAddr{IP: net.IPv4bcast, Port: port})
	_, _ = conn.WriteToUDP(probe, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})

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
