package transport

import (
	"bytes"
	"encoding/json"
	"net"
	"strconv"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/protocol"
)

// discoveryResponder listens on UDP on the same port as HTTP/WS and answers
// LAN broadcast probes (VRM_LAN_DISCOVER_V1) with server metadata JSON.
type discoveryResponder struct {
	coreSrv *core.Server
	port    int
	tls     bool
	conn    *net.UDPConn
}

func startDiscoveryResponder(coreSrv *core.Server, boundTCPAddr string, tlsEnabled bool) (*discoveryResponder, error) {
	_, portStr, err := net.SplitHostPort(boundTCPAddr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return nil, err
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
	if err != nil {
		return nil, err
	}

	d := &discoveryResponder{
		coreSrv: coreSrv,
		port:    port,
		tls:     tlsEnabled,
		conn:    conn,
	}
	go d.serveLoop()
	return d, nil
}

func (d *discoveryResponder) serveLoop() {
	buf := make([]byte, 256)
	probe := []byte(protocol.DiscoveryProbeMagic)
	for {
		n, remoteAddr, err := d.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if !bytes.Equal(bytes.TrimSpace(buf[:n]), probe) {
			continue
		}
		cfg := d.coreSrv.Config()
		st := d.coreSrv.GetStatus()
		resp := protocol.DiscoveryInfo{
			Name:            cfg.ServerName,
			Version:         core.ServerVersion,
			Port:            d.port,
			TLS:             d.tls,
			PasswordEnabled: cfg.RoomPassword != "",
			Players:         st.OnlinePlayers,
			MaxPlayers:      cfg.MaxPlayers,
		}
		if payload, err := json.Marshal(resp); err == nil {
			_, _ = d.conn.WriteToUDP(payload, remoteAddr)
		}
	}
}

func (d *discoveryResponder) Close() error {
	if d == nil || d.conn == nil {
		return nil
	}
	return d.conn.Close()
}
