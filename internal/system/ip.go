package system

import (
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const publicIPURL = "https://api.ipify.org"

var (
	publicIPOnce  sync.Once
	publicIPValue string
)

func PublicIP() string {
	publicIPOnce.Do(func() {
		publicIPValue = resolvePublicIP()
	})
	return publicIPValue
}

func resolvePublicIP() string {
	if ip := publicLookup(); ip != "" {
		return ip
	}
	if ip := outboundIP(); ip != "" {
		return ip
	}
	return "localhost"
}

func publicLookup() string {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(publicIPURL)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return ""
	}
	ip := net.ParseIP(strings.TrimSpace(string(body)))
	if ip == nil {
		return ""
	}
	return ip.String()
}

func outboundIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil || addr.IP.IsLoopback() {
		return ""
	}
	return addr.IP.String()
}
