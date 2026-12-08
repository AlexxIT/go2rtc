package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
)

var testPorts struct {
	sync.Mutex
	next, ephemeralLow, ephemeralHigh int
}

// Allocate a consecutive block of ports for listeners in a child process.
// Never hand out the same port twice during a run, even if a scenario disables
// a listener or has not started its server yet. Stay outside the kernel's
// ephemeral range so automatic TCP and UDP sockets cannot take these ports.
// Another program explicitly binding a port can still race with server startup.
func allocatePorts(t *scenario, count int) int {
	testPorts.Lock()
	defer testPorts.Unlock()

	if testPorts.next == 0 {
		b, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
		must(t, err)
		_, err = fmt.Sscan(string(b), &testPorts.ephemeralLow, &testPorts.ephemeralHigh)
		must(t, err)
		testPorts.next = 10000
	}

	for testPorts.next+count-1 <= 65535 {
		first := testPorts.next
		last := first + count - 1
		if first <= testPorts.ephemeralHigh && last >= testPorts.ephemeralLow {
			testPorts.next = testPorts.ephemeralHigh + 1
			continue
		}
		testPorts.next = last + 1
		available := true
		for port := first; port <= last; port++ {
			if !portAvailable(port) {
				available = false
				break
			}
		}
		if available {
			return first
		}
	}
	t.failf("no free block of %d ports outside the ephemeral range", count)
	return 0
}

func portAvailable(port int) bool {
	// Wildcard listeners cover both IPv4 and IPv6, including scenarios that
	// bind to a non-loopback interface or use a combined TCP/UDP ICE mux.
	address := ":" + strconv.Itoa(port)
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return false
	}
	defer ln.Close()
	pc, err := net.ListenPacket("udp", address)
	if err != nil {
		return false
	}
	pc.Close()
	return true
}
