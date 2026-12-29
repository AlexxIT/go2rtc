package webrtc

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
)

func TestFiltersIPFilter(t *testing.T) {
	tests := []struct {
		name    string
		filters *Filters
		ip      string
		want    bool
	}{
		{"nil filters", nil, "192.168.1.10", true},
		{"nil IPs", &Filters{}, "192.168.1.10", true},
		{"empty IPs", &Filters{IPs: []string{}}, "192.168.1.10", false},
		{"matching IPv4", &Filters{IPs: []string{"192.168.1.10"}}, "192.168.1.10", true},
		{"different IPv4", &Filters{IPs: []string{"192.168.1.10"}}, "192.168.1.11", false},
		{"matching IPv6", &Filters{IPs: []string{"::1"}}, "::1", true},
		{"different IPv6", &Filters{IPs: []string{"::1"}}, "2001:db8::1", false},
		{"multiple IPs", &Filters{IPs: []string{"127.0.0.1", "::1"}}, "::1", true},
		{"Docker IP", &Filters{}, "172.17.0.1", true},
		{"explicit Docker IP", &Filters{IPs: []string{"172.17.0.1"}}, "172.17.0.1", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if want, got := tt.want, tt.filters.IPFilter(net.ParseIP(tt.ip)); got != want {
				t.Fatalf("tt.filters.IPFilter(net.ParseIP(tt.ip)) = %v, want %v", got, want)
			}
		})
	}
}

func TestFiltersInterfaceFilter(t *testing.T) {
	tests := []struct {
		name    string
		filters *Filters
		iface   string
		want    bool
	}{
		{"nil filters", nil, "eth0", true},
		{"nil interfaces", &Filters{}, "eth0", true},
		{"empty interfaces", &Filters{Interfaces: []string{}}, "eth0", false},
		{"matching interface", &Filters{Interfaces: []string{"eth0"}}, "eth0", true},
		{"different interface", &Filters{Interfaces: []string{"eth0"}}, "eth1", false},
		{"multiple interfaces", &Filters{Interfaces: []string{"eth0", "eth1"}}, "eth1", true},
		{"Docker interface", &Filters{}, "docker0", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if want, got := tt.want, tt.filters.InterfaceFilter(tt.iface); got != want {
				t.Fatalf("tt.filters.InterfaceFilter(tt.iface) = %v, want %v", got, want)
			}
		})
	}
}

func TestFiltersIncludeLoopback(t *testing.T) {
	if (*Filters)(nil).IncludeLoopback() {
		t.Fatalf("(*Filters)(nil).IncludeLoopback() = true, want false")
	}
	if (&Filters{}).IncludeLoopback() {
		t.Fatalf("(&Filters{}).IncludeLoopback() = true, want false")
	}
	if !((&Filters{Loopback: true}).IncludeLoopback()) {
		t.Fatalf("(&Filters{Loopback: true}).IncludeLoopback() = false, want true")
	}
}

func TestFiltersNetwork(t *testing.T) {
	tests := []struct {
		name    string
		filters *Filters
		udp     string
		tcp     string
	}{
		{"nil filters", nil, "udp", "tcp"},
		{"nil networks", &Filters{}, "udp", "tcp"},
		{"empty networks", &Filters{Networks: []string{}}, "", ""},
		{"UDP4", &Filters{Networks: []string{"udp4"}}, "udp4", ""},
		{"UDP6", &Filters{Networks: []string{"udp6"}}, "udp6", ""},
		{"TCP4", &Filters{Networks: []string{"tcp4"}}, "", "tcp4"},
		{"TCP6", &Filters{Networks: []string{"tcp6"}}, "", "tcp6"},
		{"UDP dual stack", &Filters{Networks: []string{"udp4", "udp6"}}, "udp", ""},
		{"TCP dual stack", &Filters{Networks: []string{"tcp4", "tcp6"}}, "", "tcp"},
		{"IPv4 only", &Filters{Networks: []string{"udp4", "tcp4"}}, "udp4", "tcp4"},
		{"IPv6 only", &Filters{Networks: []string{"udp6", "tcp6"}}, "udp6", "tcp6"},
		{"mixed", &Filters{Networks: []string{"udp4", "tcp6"}}, "udp4", "tcp6"},
		{"all", &Filters{Networks: []string{"udp4", "udp6", "tcp4", "tcp6"}}, "udp", "tcp"},
		{"invalid", &Filters{Networks: []string{"invalid"}}, "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if want, got := tt.udp, tt.filters.Network("udp"); got != want {
				t.Fatalf("tt.filters.Network(\"udp\") = %q, want %q", got, want)
			}
			if want, got := tt.tcp, tt.filters.Network("tcp"); got != want {
				t.Fatalf("tt.filters.Network(\"tcp\") = %q, want %q", got, want)
			}
		})
	}
}

func testLoopbackInterface(t *testing.T, ip string) string {
	t.Helper()

	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}

	target := net.ParseIP(ip)

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 ||
			iface.Flags&net.FlagLoopback == 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			t.Fatal(err)
		}

		for _, addr := range addrs {
			if parseNetAddr(addr).Equal(target) {
				return iface.Name
			}
		}
	}

	t.Skipf("loopback interface for %s is unavailable", ip)
	return ""
}

func startTestSTUNServer(t *testing.T, network, host, mappedIP string) string {
	t.Helper()

	addr, err := net.ResolveUDPAddr(network, net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}

	conn, err := net.ListenUDP(network, addr)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
	})

	go func() {
		buf := make([]byte, 1500)

		for {
			n, remote, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}

			req := stun.Message{Raw: buf[:n]}
			if req.Decode() != nil || req.Type != stun.BindingRequest {
				continue
			}

			res, err := stun.Build(
				&req,
				stun.BindingSuccess,
				&stun.XORMappedAddress{
					IP:   net.ParseIP(mappedIP),
					Port: remote.Port,
				},
			)
			if err == nil {
				_, _ = conn.WriteToUDP(res.Raw, remote)
			}
		}
	}()

	return "stun:" + conn.LocalAddr().String()
}

func startTestTURNServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = ln.Close()
	})

	var dials atomic.Int32

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			dials.Add(1)

			go func(conn net.Conn) {
				defer conn.Close()

				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

				var req stun.Message
				if _, err := req.ReadFrom(conn); err != nil {
					return
				}

				res, err := stun.Build(
					&req,
					stun.NewType(req.Type.Method, stun.ClassErrorResponse),
					stun.CodeForbidden,
				)
				if err == nil {
					_, _ = conn.Write(res.Raw)
				}
			}(conn)
		}
	}()

	return "turn:" + ln.Addr().String() + "?transport=tcp", &dials
}

func gatherTestCandidates(
	t *testing.T, filters *Filters, servers ...webrtc.ICEServer,
) []*webrtc.ICECandidate {
	t.Helper()

	api, err := NewServerAPI("", "", filters)
	if err != nil {
		t.Fatal(err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{
		ICEServers: servers,
	})
	if err != nil {
		t.Fatal(err)
	}

	defer pc.Close()

	var candidates []*webrtc.ICECandidate
	done := make(chan struct{})

	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate != nil {
			candidates = append(candidates, candidate)
		} else {
			close(done)
		}
	})

	_, err = pc.CreateDataChannel("test", nil)
	if err != nil {
		t.Fatal(err)
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
		return candidates
	case <-time.After(10 * time.Second):
		t.Fatal("ICE gathering timed out")
		return nil
	}
}

func candidatesByType(
	candidates []*webrtc.ICECandidate, typ webrtc.ICECandidateType,
) []*webrtc.ICECandidate {
	var result []*webrtc.ICECandidate

	for _, candidate := range candidates {
		if candidate.Typ == typ {
			result = append(result, candidate)
		}
	}

	return result
}

func TestICEGatheringDefaultFilters(t *testing.T) {
	const mappedIP = "203.0.113.1"

	url := startTestSTUNServer(t, "udp4", "127.0.0.1", mappedIP)

	tests := []struct {
		name    string
		filters *Filters
	}{
		{"nil filters", nil},
		{"empty filters", &Filters{}},
		{"IPv4 only", &Filters{Networks: []string{"udp4"}}},
		{"include loopback", &Filters{
			Loopback: true,
			Networks: []string{"udp4"},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates := gatherTestCandidates(t, tt.filters, webrtc.ICEServer{
				URLs: []string{url},
			})

			srflx := candidatesByType(candidates, webrtc.ICECandidateTypeSrflx)

			if got := len(srflx); got != 1 {
				t.Fatalf("len(srflx) = %v, want %v", got, 1)
			}
			if got := srflx[0].Address; got != mappedIP {
				t.Fatalf("srflx[0].Address = %q, want %q", got, mappedIP)
			}
			if got := srflx[0].RelatedAddress; got != "0.0.0.0" {
				t.Fatalf("srflx[0].RelatedAddress = %q, want %q", got, "0.0.0.0")
			}
		})
	}
}

func TestICEGatheringFilters(t *testing.T) {
	const (
		localIP   = "127.0.0.1"
		mappedIP  = "203.0.113.1"
		missingIP = "192.0.2.123"
	)

	iface := testLoopbackInterface(t, localIP)

	// Use a name that does not belong to any local interface.
	missingIface := "go2rtc-test-nonexistent"
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}

	for _, itf := range ifaces {
		if want, got := missingIface, itf.Name; got == want {
			t.Fatalf("itf.Name = %q, want different from %q", got, want)
		}

		addrs, err := itf.Addrs()
		if err != nil {
			t.Fatal(err)
		}

		for _, addr := range addrs {
			if parseNetAddr(addr).Equal(net.ParseIP(missingIP)) {
				t.Fatalf("parseNetAddr(addr).Equal(net.ParseIP(missingIP)) = true, want false")
			}
		}
	}

	url := startTestSTUNServer(t, "udp4", localIP, mappedIP)

	tests := []struct {
		name       string
		interfaces []string
		ips        []string
		want       bool
	}{
		{
			name: "empty IPs",
			ips:  []string{},
		},
		{
			name:       "empty interfaces",
			interfaces: []string{},
		},
		{
			name: "matching IP",
			ips:  []string{localIP},
			want: true,
		},
		{
			name: "nonexistent IP",
			ips:  []string{missingIP},
		},
		{
			name: "multiple IPs",
			ips:  []string{missingIP, localIP},
			want: true,
		},
		{
			name:       "matching interface",
			interfaces: []string{iface},
			want:       true,
		},
		{
			name:       "nonexistent interface",
			interfaces: []string{missingIface},
		},
		{
			name:       "multiple interfaces",
			interfaces: []string{missingIface, iface},
			want:       true,
		},
		{
			name:       "matching interface and IP",
			interfaces: []string{iface},
			ips:        []string{localIP},
			want:       true,
		},
		{
			name:       "matching interface and nonexistent IP",
			interfaces: []string{iface},
			ips:        []string{missingIP},
		},
		{
			name:       "nonexistent interface and matching IP",
			interfaces: []string{missingIface},
			ips:        []string{localIP},
		},
		{
			name:       "nonexistent interface and IP",
			interfaces: []string{missingIface},
			ips:        []string{missingIP},
		},
		{
			name:       "empty interfaces and matching IP",
			interfaces: []string{},
			ips:        []string{localIP},
		},
		{
			name:       "matching interface and empty IPs",
			interfaces: []string{iface},
			ips:        []string{},
		},
		{
			name:       "empty interfaces and IPs",
			interfaces: []string{},
			ips:        []string{},
		},
		{
			name:       "multiple interfaces and IPs",
			interfaces: []string{missingIface, iface},
			ips:        []string{missingIP, localIP},
			want:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filters := &Filters{
				Loopback:   true,
				Interfaces: tt.interfaces,
				IPs:        tt.ips,
				Networks:   []string{"udp4"},
			}

			candidates := gatherTestCandidates(t, filters, webrtc.ICEServer{
				URLs: []string{url},
			})

			host := candidatesByType(candidates, webrtc.ICECandidateTypeHost)
			srflx := candidatesByType(candidates, webrtc.ICECandidateTypeSrflx)

			if !tt.want {
				if got := len(host); got != 0 {
					t.Fatalf("len(host) = %v, want %v", got, 0)
				}
				if got := len(srflx); got != 0 {
					t.Fatalf("len(srflx) = %v, want %v", got, 0)
				}
				return
			}

			if got := len(host); got == 0 {
				t.Fatalf("len(host) = %v, want nonzero, not %v", got, 0)
			}

			if tt.ips != nil {
				for _, candidate := range host {
					if got := candidate.Address; got != localIP {
						t.Fatalf("candidate.Address = %q, want %q", got, localIP)
					}
				}

				if got := len(srflx); got != 1 {
					t.Fatalf("len(srflx) = %v, want %v", got, 1)
				}
			}

			if got := len(srflx); got == 0 {
				t.Fatalf("len(srflx) = %v, want nonzero, not %v", got, 0)
			}

			for _, candidate := range srflx {
				if got := candidate.Address; got != mappedIP {
					t.Fatalf("candidate.Address = %q, want %q", got, mappedIP)
				}
				// Pion ICE v4.4.10 hides related addresses by default.
				if got := candidate.RelatedAddress; got != "0.0.0.0" {
					t.Fatalf("candidate.RelatedAddress = %q, want %q", got, "0.0.0.0")
				}
				if got := candidate.RelatedPort; got != 9 {
					t.Fatalf("candidate.RelatedPort = %v, want %v", got, 9)
				}
			}
		})
	}
}

func TestICEGatheringLoopback(t *testing.T) {
	const localIP = "127.0.0.1"

	testLoopbackInterface(t, localIP)

	url := startTestSTUNServer(t, "udp4", localIP, "203.0.113.1")

	for _, loopback := range []bool{false, true} {
		name := "disabled"
		if loopback {
			name = "enabled"
		}

		t.Run(name, func(t *testing.T) {
			filters := &Filters{
				Loopback: loopback,
				IPs:      []string{localIP},
				Networks: []string{"udp4"},
			}

			candidates := gatherTestCandidates(t, filters, webrtc.ICEServer{
				URLs: []string{url},
			})

			host := candidatesByType(candidates, webrtc.ICECandidateTypeHost)
			srflx := candidatesByType(candidates, webrtc.ICECandidateTypeSrflx)

			if loopback {
				if got := len(host); got == 0 {
					t.Fatalf("len(host) = %v, want nonzero, not %v", got, 0)
				}
				if got := len(srflx); got != 1 {
					t.Fatalf("len(srflx) = %v, want %v", got, 1)
				}
				if got := srflx[0].RelatedAddress; got != "0.0.0.0" {
					t.Fatalf("srflx[0].RelatedAddress = %q, want %q", got, "0.0.0.0")
				}
				if got := srflx[0].RelatedPort; got != 9 {
					t.Fatalf("srflx[0].RelatedPort = %v, want %v", got, 9)
				}
			} else {
				if got := len(host); got != 0 {
					t.Fatalf("len(host) = %v, want %v", got, 0)
				}
				if got := len(srflx); got != 0 {
					t.Fatalf("len(srflx) = %v, want %v", got, 0)
				}
			}
		})
	}
}

func TestICEGatheringTURN(t *testing.T) {
	const localIP = "127.0.0.1"

	iface := testLoopbackInterface(t, localIP)

	tests := []struct {
		name    string
		filters *Filters
		want    int32
	}{
		{
			name: "nil filters",
			want: 1,
		},
		{
			name:    "empty filters",
			filters: &Filters{},
			want:    1,
		},
		{
			name: "default IPv4 filters",
			filters: &Filters{
				Loopback: true,
				Networks: []string{"udp4", "tcp4"},
			},
			want: 1,
		},
		{
			name: "matching IP",
			filters: &Filters{
				Loopback: true,
				IPs:      []string{localIP},
				Networks: []string{"udp4", "tcp4"},
			},
			want: 1,
		},
		{
			name: "matching interface and IP",
			filters: &Filters{
				Loopback:   true,
				Interfaces: []string{iface},
				IPs:        []string{localIP},
				Networks:   []string{"udp4", "tcp4"},
			},
			want: 1,
		},
		{
			name: "empty IPs",
			filters: &Filters{
				Loopback: true,
				IPs:      []string{},
				Networks: []string{"udp4", "tcp4"},
			},
		},
		{
			name: "empty interfaces",
			filters: &Filters{
				Loopback:   true,
				Interfaces: []string{},
				Networks:   []string{"udp4", "tcp4"},
			},
		},
		{
			name: "loopback disabled",
			filters: &Filters{
				IPs:      []string{localIP},
				Networks: []string{"udp4", "tcp4"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, dials := startTestTURNServer(t)

			gatherTestCandidates(t, tt.filters, webrtc.ICEServer{
				URLs:       []string{url},
				Username:   "user",
				Credential: "pass",
			})

			if want, got := tt.want, dials.Load(); got != want {
				t.Fatalf("dials.Load() = %v, want %v", got, want)
			}
		})
	}
}

func TestNewUDPMuxIPv6(t *testing.T) {
	testLoopbackInterface(t, "::1")

	conn, err := net.ListenUDP("udp6", &net.UDPAddr{
		IP: net.ParseIP("::1"),
	})
	if err != nil {
		t.Skipf("IPv6 is unavailable: %v", err)
	}
	_ = conn.Close()

	mux := newUDPMux(":0", &Filters{Loopback: true, IPs: []string{"::1"}})
	if mux == nil {
		t.Fatalf("newUDPMux(%q, filters) = nil, want non-nil", ":0")
	}
	defer mux.Close()

	addrs := mux.GetListenAddresses()
	if len(addrs) != 1 || !addrs[0].(*net.UDPAddr).IP.Equal(net.IPv6loopback) {
		t.Fatalf("mux.GetListenAddresses() = %v, want [::1]", addrs)
	}
}

func TestICEGatheringIPv6(t *testing.T) {
	const (
		localIP  = "::1"
		mappedIP = "2001:db8::1"
	)

	iface := testLoopbackInterface(t, localIP)

	conn, err := net.ListenUDP("udp6", &net.UDPAddr{
		IP: net.ParseIP(localIP),
	})
	if err != nil {
		t.Skipf("IPv6 is unavailable: %v", err)
	}
	_ = conn.Close()

	url := startTestSTUNServer(t, "udp6", localIP, mappedIP)

	tests := []struct {
		name    string
		filters *Filters
		related string
	}{
		{
			name: "default IPv6",
			filters: &Filters{
				Loopback: true,
				Networks: []string{"udp6"},
			},
			related: "::",
		},
		{
			name: "default dual stack",
			filters: &Filters{
				Loopback: true,
				Networks: []string{"udp4", "udp6"},
			},
			related: "::",
		},
		{
			// Pion excludes ::1 in isSupportedIPv6Partial.
			name: "explicit IPv6 loopback",
			filters: &Filters{
				Loopback: true,
				IPs:      []string{localIP},
				Networks: []string{"udp6"},
			},
		},
		{
			name: "explicit interface and IPv6 loopback",
			filters: &Filters{
				Loopback:   true,
				Interfaces: []string{iface},
				IPs:        []string{localIP},
				Networks:   []string{"udp6"},
			},
		},
		{
			name: "explicit dual stack loopback",
			filters: &Filters{
				Loopback: true,
				IPs:      []string{"127.0.0.1", localIP},
				Networks: []string{"udp4", "udp6"},
			},
		},
		{
			name: "IPv4 filter on IPv6 network",
			filters: &Filters{
				Loopback: true,
				IPs:      []string{"127.0.0.1"},
				Networks: []string{"udp6"},
			},
		},
		{
			name: "empty IPs",
			filters: &Filters{
				Loopback: true,
				IPs:      []string{},
				Networks: []string{"udp6"},
			},
		},
		{
			name: "empty interfaces",
			filters: &Filters{
				Loopback:   true,
				Interfaces: []string{},
				Networks:   []string{"udp6"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates := gatherTestCandidates(t, tt.filters, webrtc.ICEServer{
				URLs: []string{url},
			})

			srflx := candidatesByType(candidates, webrtc.ICECandidateTypeSrflx)

			if tt.related == "" {
				if got := len(srflx); got != 0 {
					t.Fatalf("len(srflx) = %v, want %v", got, 0)
				}
				return
			}

			if got := len(srflx); got != 1 {
				t.Fatalf("len(srflx) = %v, want %v", got, 1)
			}
			if got := srflx[0].Address; got != mappedIP {
				t.Fatalf("srflx[0].Address = %q, want %q", got, mappedIP)
			}
			if want, got := tt.related, srflx[0].RelatedAddress; got != want {
				t.Fatalf("srflx[0].RelatedAddress = %q, want %q", got, want)
			}
		})
	}
}
