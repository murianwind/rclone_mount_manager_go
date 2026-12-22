package engine

import (
	"net"
	"time"
)

// ConnectivityProbeAddrs are the TCP endpoints the network monitor tries.
// Any one answering means "online": a network that blocks one of them
// (some block outside DNS on port 53) still counts as connected. The
// Python version used only 8.8.8.8:53.
var ConnectivityProbeAddrs = []string{"1.1.1.1:443", "8.8.8.8:443", "8.8.8.8:53"}

// IsAnyReachable tries a TCP connection to every addr at once and reports
// whether at least one succeeded within timeout.
func IsAnyReachable(addrs []string, timeout time.Duration) bool {
	if len(addrs) == 0 {
		return false
	}
	results := make(chan bool, len(addrs))
	for _, addr := range addrs {
		go func(addr string) {
			conn, err := net.DialTimeout("tcp", addr, timeout)
			if err == nil {
				_ = conn.Close()
			}
			results <- err == nil
		}(addr)
	}
	for range addrs {
		if <-results {
			return true
		}
	}
	return false
}
