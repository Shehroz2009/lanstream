package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"sort"
	"strings"
)

// GenerateToken returns a cryptographically random hex token for host control auth.
func GenerateToken(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "lanstream-host-token"
	}
	return hex.EncodeToString(b)
}

// DiscoverLANIPs returns non-loopback IPv4 addresses on active network interfaces.
func DiscoverLANIPs() []string {
	var ips []string
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				var ip net.IP
				switch v := addr.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				if ip == nil || ip.IsLoopback() {
					continue
				}
				ip4 := ip.To4()
				if ip4 == nil {
					continue
				}
				ips = append(ips, ip4.String())
			}
		}
	}

	// Fallback for Android 11+ where netlink interface enumeration is blocked by SELinux
	if len(ips) == 0 {
		if conn, err := net.Dial("udp4", "8.8.8.8:80"); err == nil {
			if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil && !ua.IP.IsLoopback() {
				if ip4 := ua.IP.To4(); ip4 != nil {
					ips = append(ips, ip4.String())
				}
			}
			_ = conn.Close()
		}
	}

	sort.Slice(ips, func(i, j int) bool {
		return ipPriority(ips[i]) < ipPriority(ips[j])
	})
	return ips
}

func ipPriority(ip string) int {
	switch {
	case strings.HasPrefix(ip, "192.168."):
		return 0
	case strings.HasPrefix(ip, "10."):
		return 1
	case strings.HasPrefix(ip, "172."):
		return 2
	default:
		return 3
	}
}

// FormatLANURLs builds viewer HTTP URLs for all discovered LAN IPs.
func FormatLANURLs(port int) []string {
	ips := DiscoverLANIPs()
	urls := make([]string, 0, len(ips))
	for _, ip := range ips {
		urls = append(urls, fmt.Sprintf("http://%s:%d", ip, port))
	}
	return urls
}

// IsLoopbackRemoteAddr checks whether an http.Request.RemoteAddr originates from localhost.
func IsLoopbackRemoteAddr(remoteAddr string) bool {
	host := ClientIP(remoteAddr)
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// DiscoverLocalIPs returns a set of all IP addresses assigned to local network interfaces.
func DiscoverLocalIPs() map[string]struct{} {
	set := make(map[string]struct{})
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				set[ip4.String()] = struct{}{}
			} else {
				set[ip.String()] = struct{}{}
			}
		}
	}
	for _, s := range DiscoverLANIPs() {
		set[s] = struct{}{}
	}
	return set
}

// IsLocalMachineRemoteAddr reports whether remoteAddr belongs to the server machine itself
// (loopback or one of the server's own LAN interface IPs).
func IsLocalMachineRemoteAddr(remoteAddr string) bool {
	if IsLoopbackRemoteAddr(remoteAddr) {
		return true
	}
	host := ClientIP(remoteAddr)
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			host = ip4.String()
		} else {
			host = ip.String()
		}
	}
	_, ok := DiscoverLocalIPs()[host]
	return ok
}

// ClientIP extracts the IP address without port from RemoteAddr.
func ClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	return strings.Trim(host, "[]")
}

// SummarizeDevice converts an HTTP User-Agent string into a concise OS + browser label.
func SummarizeDevice(ua string) string {
	l := strings.ToLower(ua)
	osName := "Устройство"
	switch {
	case strings.Contains(l, "iphone"):
		osName = "iPhone"
	case strings.Contains(l, "ipad"):
		osName = "iPad"
	case strings.Contains(l, "android"):
		osName = "Android"
	case strings.Contains(l, "windows"):
		osName = "Windows"
	case strings.Contains(l, "macintosh") || strings.Contains(l, "mac os x"):
		osName = "macOS"
	case strings.Contains(l, "linux"):
		osName = "Linux"
	}

	browser := ""
	switch {
	case strings.Contains(l, "edg/") || strings.Contains(l, "edga/") || strings.Contains(l, "edgios/"):
		browser = "Edge"
	case strings.Contains(l, "opr/") || strings.Contains(l, "opera"):
		browser = "Opera"
	case strings.Contains(l, "yabrowser"):
		browser = "Yandex"
	case strings.Contains(l, "firefox") || strings.Contains(l, "fxios"):
		browser = "Firefox"
	case strings.Contains(l, "chrome") || strings.Contains(l, "crios"):
		browser = "Chrome"
	case strings.Contains(l, "safari"):
		browser = "Safari"
	}

	if browser != "" {
		return osName + " · " + browser
	}
	return osName
}
