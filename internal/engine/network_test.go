package engine

import (
	"net"
	"testing"
	"time"
)

func givenListener(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start test listener: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return ln.Addr().String()
}

func TestIsAnyReachable(t *testing.T) {
	Scenario(t, "GIVEN a reachable host WHEN connectivity is checked THEN it reports available", func(t *testing.T) {
		if !IsAnyReachable([]string{givenListener(t)}, time.Second) {
			t.Errorf("expected true against a live listener")
		}
	})

	Scenario(t, "GIVEN one target blocked and another reachable WHEN connectivity is checked THEN it still reports available (#28)", func(t *testing.T) {
		if !IsAnyReachable([]string{"127.0.0.1:1", givenListener(t)}, time.Second) {
			t.Errorf("one reachable target should be enough")
		}
	})

	// Negative case: this is what the network-monitor's "disconnected"
	// branch depends on being detected correctly.
	Scenario(t, "GIVEN nothing listening on any target (network disconnected) WHEN connectivity is checked THEN it reports unavailable", func(t *testing.T) {
		if IsAnyReachable([]string{"127.0.0.1:1"}, 200*time.Millisecond) {
			t.Errorf("expected false with nothing listening")
		}
	})

	Scenario(t, "GIVEN no targets WHEN connectivity is checked THEN it reports unavailable (boundary)", func(t *testing.T) {
		if IsAnyReachable(nil, time.Second) {
			t.Errorf("expected false with no targets")
		}
	})
}
