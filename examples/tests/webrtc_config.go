package main

import (
	"net"
	"strconv"
	"strings"

	pion "github.com/pion/webrtc/v4"
)

// Each config is tested in a separate go2rtc process. A complete WHIP answer
// is used so the check does not depend on sleeps or the order of trickle ICE.
func webRTCConfigScenarios(root, binary string) []testCase {
	var cases []testCase
	add := func(name string, run func(*scenario)) { cases = append(cases, testCase{name: name, run: run}) }
	for _, tc := range []struct {
		name, mode string
	}{
		{"WebRTCListenRandomUDP", "random"},
		{"WebRTCListenTCP", "tcp"},
		{"WebRTCListenUDP", "udp"},
		{"WebRTCListenTCPUDP", "both"},
		{"WebRTCUDPPorts", "range"},
	} {
		add(tc.name, func(t *scenario) { webRTCListen(t, root, binary, tc.mode) })
	}
	for _, tc := range []struct {
		name    string
		filters map[string]any
		want    string
	}{
		{"WebRTCFilterLoopbackDisabled", map[string]any{"loopback": false, "ips": []string{"127.0.0.1"}}, ""},
		{"WebRTCFilterIPsEmpty", map[string]any{"ips": []string{}}, ""},
		{"WebRTCFilterIPsMissing", map[string]any{"ips": []string{"192.0.2.123"}}, ""},
		{"WebRTCFilterInterfacesEmpty", map[string]any{"interfaces": []string{}}, ""},
		{"WebRTCFilterInterfacesMissing", map[string]any{"interfaces": []string{"go2rtc-test-nonexistent"}}, ""},
		{"WebRTCFilterCandidatesEmpty", map[string]any{"candidates": []string{}}, ""},
		{"WebRTCFilterCandidatesLoopback", map[string]any{"candidates": []string{"127.0.0.1"}}, "127.0.0.1"},
		{"WebRTCFilterNetworksEmpty", map[string]any{"networks": []string{}}, ""},
	} {
		add(tc.name, func(t *scenario) {
			filters := map[string]any{"loopback": true, "networks": []string{"udp4"}}
			for k, v := range tc.filters {
				filters[k] = v
			}
			c := webRTCConfigCandidates(t, root, binary, "", filters, nil)
			checkWebRTCHosts(t, c, tc.want)
		})
	}
	add("WebRTCFilterNetworkIPv6", func(t *scenario) {
		// Pion's automatic interface gathering excludes ::1. An explicit
		// IPv6 UDP mux can advertise loopback without that restriction.
		ln, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
		must(t, err)
		address := ln.LocalAddr().String()
		port := strconv.Itoa(ln.LocalAddr().(*net.UDPAddr).Port)
		must(t, ln.Close())
		filters := map[string]any{"loopback": true, "networks": []string{"udp6"}, "ips": []string{"::1"}}
		c := webRTCConfigCandidates(t, root, binary, address+"/udp", filters, nil)
		checkWebRTCHosts(t, c, "::1")
		for candidate := range c {
			require(t, strings.Fields(candidate)[5] == port, "wrong IPv6 UDP port: %s, want %s", candidate, port)
		}
	})
	add("WebRTCFilterInterfaces", func(t *scenario) {
		ifaces, err := net.Interfaces()
		must(t, err)
		var loopback string
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback != 0 && iface.Flags&net.FlagUp != 0 {
				loopback = iface.Name
				break
			}
		}
		require(t, loopback != "", "no loopback interface")
		filters := map[string]any{"loopback": true, "networks": []string{"udp4"}, "interfaces": []string{loopback}, "ips": []string{"127.0.0.1"}}
		checkWebRTCHosts(t, webRTCConfigCandidates(t, root, binary, "", filters, nil), "127.0.0.1")
	})
	add("WebRTCManualCandidates", func(t *scenario) {
		filters := map[string]any{"loopback": true, "networks": []string{"udp4", "tcp4"}, "candidates": []string{}}
		c := webRTCConfigCandidates(t, root, binary, "", filters, []string{"192.0.2.10:8555", "192.0.2.20:8555"})
		priority := map[string]map[string]int{}
		for candidate := range c {
			f := strings.Fields(candidate)
			require(t, len(f) >= 8 && f[7] == "host" && f[5] == "8555", "unexpected candidate: %s", candidate)
			require(t, f[4] == "192.0.2.10" || f[4] == "192.0.2.20", "unexpected auto-discovered candidate: %s", candidate)
			if priority[f[2]] == nil {
				priority[f[2]] = map[string]int{}
			}
			v, err := strconv.Atoi(f[3])
			must(t, err)
			priority[f[2]][f[4]] = v
		}
		for _, network := range []string{"udp", "tcp"} {
			p := priority[network]
			require(t, len(p) == 2 && p["192.0.2.10"] > p["192.0.2.20"] && p["192.0.2.20"] > 0, "wrong manual candidate priorities: %s %v", network, p)
		}
	})
	add("WebRTCManualCandidatePriority", func(t *scenario) {
		listen := net.JoinHostPort("127.0.0.1", strconv.Itoa(webRTCFreePort(t)))
		filters := map[string]any{"loopback": true, "networks": []string{"udp4", "tcp4"}, "ips": []string{"127.0.0.1"}}
		c := webRTCConfigCandidates(t, root, binary, listen, filters, []string{"192.0.2.10:8555", "192.0.2.20:8555"})
		priority := map[string]map[string]int{}
		for candidate := range c {
			f := strings.Fields(candidate)
			require(t, len(f) >= 8 && f[7] == "host", "unexpected candidate: %s", candidate)
			if priority[f[2]] == nil {
				priority[f[2]] = map[string]int{}
			}
			v, err := strconv.Atoi(f[3])
			must(t, err)
			priority[f[2]][f[4]] = v
		}
		for _, network := range []string{"udp", "tcp"} {
			p := priority[network]
			require(t, len(p) == 3 && p["127.0.0.1"] > p["192.0.2.10"] &&
				p["192.0.2.10"] > p["192.0.2.20"] && p["192.0.2.20"] > 0,
				"wrong host candidate priorities: %s %v", network, p)
		}
	})
	add("WebRTCManualSTUN", func(t *scenario) {
		f := newICEFixture(t)
		filters := map[string]any{"loopback": true, "networks": []string{"udp4"}, "candidates": []string{}}
		// Use only the STUN URL. The advertised port must be the configured
		// external port, not the ephemeral port observed by the STUN server.
		s := newWebRTCConfiguredServer(t, root, binary, f.servers[:1], "", filters, func(_ *server, c map[string]any) {
			c["webrtc"].(map[string]any)["candidates"] = []string{"stun:18555"}
		})
		pc := webRTCPeer(t, pion.RTPTransceiverDirectionSendonly)
		c := iceCandidates{}
		c.add(webRTCWHIP(t, s, pc))
		found := false
		for candidate := range c {
			fields := strings.Fields(candidate)
			if len(fields) >= 8 && fields[7] == "host" && fields[4] == testMappedIP && fields[5] == "18555" && fields[2] == "udp" {
				found = true
			}
		}
		require(t, found, "missing manual STUN candidate: %v", c)
		require(t, f.stunSockets.Load() >= 1, "configured STUN server was not contacted")
	})
	return cases
}

func webRTCConfigCandidates(t *scenario, root, binary, listen string, filters map[string]any, manual []string) iceCandidates {
	s := newWebRTCConfiguredServer(t, root, binary, nil, listen, filters, func(_ *server, c map[string]any) {
		if manual != nil {
			c["webrtc"].(map[string]any)["candidates"] = manual
		}
	})
	pc := webRTCPeer(t, pion.RTPTransceiverDirectionSendonly)
	c := iceCandidates{}
	c.add(webRTCWHIP(t, s, pc))
	return c
}

func checkWebRTCHosts(t *scenario, c iceCandidates, want string) {
	found := false
	for candidate := range c {
		f := strings.Fields(candidate)
		require(t, len(f) >= 8 && f[7] == "host" && f[2] == "udp", "unexpected candidate without ICE servers: %s", candidate)
		require(t, want != "" && f[4] == want, "unexpected host candidate: %s (want %q)", candidate, want)
		found = true
	}
	require(t, found == (want != ""), "host candidates: %v, want %q", c, want)
}

func webRTCFreePort(t *scenario) int {
	// Both transports must be available at the same port for a fixed mux.
	for i := 0; i < 10; i++ {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		must(t, err)
		port := ln.Addr().(*net.TCPAddr).Port
		udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		_ = ln.Close()
		if err == nil {
			_ = udp.Close()
			return port
		}
	}
	t.failf("no free TCP/UDP port")
	return 0
}

func webRTCListen(t *scenario, root, binary, mode string) {
	port := webRTCFreePort(t)
	listen := ""
	filters := map[string]any{"loopback": true, "networks": []string{"udp4", "tcp4"}, "ips": []string{"127.0.0.1"}}
	switch mode {
	case "tcp", "udp", "both":
		listen = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if mode == "both" {
			// Exercise wildcard binding with explicit IP filters.
			listen = ":" + strconv.Itoa(port)
		} else {
			listen += "/" + mode
		}
	case "range":
		// The selected free port is in the range. Only one IPv4 address
		// and no STUN/TURN servers are configured.
		filters["udp_ports"] = []int{port - 3, port}
	}
	c := webRTCConfigCandidates(t, root, binary, listen, filters, nil)
	udp, tcp := false, false
	for candidate := range c {
		f := strings.Fields(candidate)
		require(t, len(f) >= 8 && f[7] == "host" && f[4] == "127.0.0.1", "unexpected host candidate: %s", candidate)
		p, err := strconv.Atoi(f[5])
		must(t, err)
		require(t, p > 0, "invalid candidate port: %s", candidate)
		switch f[2] {
		case "udp":
			udp = true
			if mode == "udp" || mode == "both" {
				require(t, p == port, "wrong UDP port: %s, want %d", candidate, port)
			}
			if mode == "range" {
				require(t, p >= port-3 && p <= port, "UDP port outside configured range: %s", candidate)
			}
		case "tcp":
			tcp = true
			require(t, p == port && len(f) >= 10 && f[8] == "tcptype" && f[9] == "passive", "wrong TCP candidate: %s", candidate)
		default:
			t.failf("unexpected candidate network: %s", candidate)
		}
	}
	require(t, udp && tcp == (mode == "tcp" || mode == "both"), "wrong candidates for listen mode %s: %v", mode, c)
}
