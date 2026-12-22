package webrtc

import (
	"fmt"
	"net"
	"slices"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/webrtc/v4"
)

// ReceiveMTU = Ethernet MTU (1500) - IP Header (20) - UDP Header (8)
// https://ffmpeg.org/ffmpeg-all.html#Muxer
const ReceiveMTU = 1472

func NewAPI() (*webrtc.API, error) {
	return NewServerAPI("", "", nil)
}

type Filters struct {
	Candidates []string `yaml:"candidates"`
	Loopback   bool     `yaml:"loopback"`
	Interfaces []string `yaml:"interfaces"`
	IPs        []string `yaml:"ips"`
	Networks   []string `yaml:"networks"`
	UDPPorts   []uint16 `yaml:"udp_ports"`
}

func (f *Filters) Network(protocol string) string {
	if f == nil || f.Networks == nil {
		return protocol
	}
	v4 := slices.Contains(f.Networks, protocol+"4")
	v6 := slices.Contains(f.Networks, protocol+"6")
	if v4 && v6 {
		return protocol
	} else if v4 {
		return protocol + "4"
	} else if v6 {
		return protocol + "6"
	}
	return ""
}

func (f *Filters) NetIPs() (ips []net.IP) {
	itfs, _ := net.Interfaces()
	for _, itf := range itfs {
		if itf.Flags&net.FlagUp == 0 {
			continue
		}
		if !f.IncludeLoopback() && itf.Flags&net.FlagLoopback != 0 {
			continue
		}
		if !f.InterfaceFilter(itf.Name) {
			continue
		}

		addrs, _ := itf.Addrs()
		for _, addr := range addrs {
			ip := parseNetAddr(addr)
			if ip == nil || !f.IPFilter(ip) {
				continue
			}
			ips = append(ips, ip)
		}
	}
	return
}

func parseNetAddr(addr net.Addr) net.IP {
	switch addr := addr.(type) {
	case *net.IPNet:
		return addr.IP
	case *net.IPAddr:
		return addr.IP
	}
	return nil
}

func (f *Filters) IncludeLoopback() bool {
	return f != nil && f.Loopback
}

func (f *Filters) InterfaceFilter(name string) bool {
	return f == nil || f.Interfaces == nil || slices.Contains(f.Interfaces, name)
}

func (f *Filters) IPFilter(ip net.IP) bool {
	return f == nil || f.IPs == nil || slices.Contains(f.IPs, ip.String())
}

// registerInterceptors is webrtc.RegisterDefaultInterceptors (pion/webrtc/v4@v4.2.25
// interceptor.go:33-74: NACK, RTCP reports, simulcast header extensions, stats,
// TWCC sender) with a NACK limiter in front of the NACK responder. The limiter
// must be added first: the chain hands incoming RTCP to interceptors in
// registry order, so a filter added after the responder would not protect it.
func registerInterceptors(m *webrtc.MediaEngine, i *interceptor.Registry) error {
	i.Add(newNackLimiter(nackMaxResendBytesPerSec, nackMaxResendsPerSeq))

	if err := webrtc.ConfigureNackWithOptions(m, i, nil, nack.ResponderSize(nackBufferSize)); err != nil {
		return err
	}
	if err := webrtc.ConfigureRTCPReports(i); err != nil {
		return err
	}
	if err := webrtc.ConfigureSimulcastExtensionHeaders(m); err != nil {
		return err
	}
	if err := webrtc.ConfigureStatsInterceptor(i); err != nil {
		return err
	}
	return webrtc.ConfigureTWCCSender(m, i)
}

func NewServerAPI(network, address string, filters *Filters) (*webrtc.API, error) {
	// for debug logs add to env: `PION_LOG_DEBUG=all`
	m := &webrtc.MediaEngine{}
	//if err := m.RegisterDefaultCodecs(); err != nil {
	//	return nil, err
	//}
	if err := RegisterDefaultCodecs(m); err != nil {
		return nil, err
	}

	i := &interceptor.Registry{}
	if err := registerInterceptors(m, i); err != nil {
		return nil, err
	}

	s := webrtc.SettingEngine{}

	// fix https://github.com/pion/webrtc/pull/2407
	s.SetDTLSInsecureSkipHelloVerify(true)

	s.SetIncludeLoopbackCandidate(filters.IncludeLoopback())

	// Non-nil interface or IP filters cause Pion to gather
	// STUN/TURN candidates separately for each local IP.
	if filters != nil {
		if filters.Interfaces != nil {
			s.SetInterfaceFilter(filters.InterfaceFilter)
		}
		if filters.IPs != nil {
			s.SetIPFilter(filters.IPFilter)
		}
	}

	var networkTypes []webrtc.NetworkType
	if filters != nil && filters.Networks != nil {
		for _, s := range filters.Networks {
			if networkType, err := webrtc.NewNetworkType(s); err == nil {
				networkTypes = append(networkTypes, networkType)
			}
		}
	} else {
		// default network types - all
		networkTypes = []webrtc.NetworkType{
			webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6,
			webrtc.NetworkTypeTCP4, webrtc.NetworkTypeTCP6,
		}
	}
	s.SetNetworkTypes(networkTypes)

	if filters != nil && len(filters.UDPPorts) == 2 {
		_ = s.SetEphemeralUDPPortRange(filters.UDPPorts[0], filters.UDPPorts[1])
	}

	// If you don't specify an address, this won't cause an error.
	// Connections can still be established using random UDP addresses.
	if address != "" {
		// Both newMux functions respect filters and do not raise an error
		// if the port cannot be listened on.
		if network == "" || network == "tcp" {
			tcpMux := newTCPMux(address, filters)
			s.SetICETCPMux(tcpMux)
		}
		if network == "" || network == "udp" {
			udpMux := newUDPMux(address, filters)
			s.SetICEUDPMux(udpMux)
		}
	}

	return webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithInterceptorRegistry(i),
		webrtc.WithSettingEngine(s),
	), nil
}

// OnNewListener temporary ugly solution for log
var OnNewListener = func(ln any) {}

func newTCPMux(address string, filters *Filters) ice.TCPMux {
	networkTCP := filters.Network("tcp") // tcp or tcp4 or tcp6
	if ln, _ := net.Listen(networkTCP, address); ln != nil {
		OnNewListener(ln)
		return webrtc.NewICETCPMux(nil, ln, 8)
	}
	return nil
}

func newUDPMux(address string, filters *Filters) ice.UDPMux {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil
	}

	// UDPMux should not listening on unspecified address.
	// So we will create a listener on all available interfaces.
	// We can't use ice.NewMultiUDPMuxFromPort, because it sometimes crashes with an error:
	//     listen udp [***]:8555: bind: cannot assign requested address
	var addrs []string
	if host == "" {
		for _, ip := range filters.NetIPs() {
			addrs = append(addrs, fmt.Sprintf("%s:%s", ip, port))
		}
	} else {
		addrs = []string{address}
	}

	networkUDP := filters.Network("udp") // udp or udp4 or udp6

	var muxes []ice.UDPMux
	for _, addr := range addrs {
		if ln, _ := net.ListenPacket(networkUDP, addr); ln != nil {
			// large keyframes (4K H265/AV1) are written in bursts of hundreds
			// of packets; the default socket buffer (net.core.wmem_default,
			// often ~208KB) drops much of such a burst
			if udpConn, ok := ln.(*net.UDPConn); ok {
				_ = udpConn.SetWriteBuffer(4 << 20)
				_ = udpConn.SetReadBuffer(1 << 20)
			}
			OnNewListener(ln)
			mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: ln})
			muxes = append(muxes, mux)
		}
	}

	switch len(muxes) {
	case 0:
		return nil
	case 1:
		return muxes[0]
	}
	return ice.NewMultiUDPMuxDefault(muxes...)
}

func RegisterDefaultCodecs(m *webrtc.MediaEngine) error {
	for _, codec := range []webrtc.RTPCodecParameters{
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:    webrtc.MimeTypeOpus,
				ClockRate:   48000,
				Channels:    2,
				SDPFmtpLine: "minptime=10;useinbandfec=1",
			},
			PayloadType: 101, //111,
		},
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:  webrtc.MimeTypePCMU,
				ClockRate: 8000,
			},
			PayloadType: 0,
		},
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:  webrtc.MimeTypePCMA,
				ClockRate: 8000,
			},
			PayloadType: 8,
		},
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:  webrtc.MimeTypeG722,
				ClockRate: 8000,
			},
			PayloadType: 9,
		},
	} {
		if err := m.RegisterCodec(codec, webrtc.RTPCodecTypeAudio); err != nil {
			return err
		}
	}

	videoRTCPFeedback := []webrtc.RTCPFeedback{
		{"goog-remb", ""},
		{"ccm", "fir"},
		{"nack", ""},
		{"nack", "pli"},
	}
	for _, codec := range []webrtc.RTPCodecParameters{
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeH264,
				ClockRate:    90000,
				SDPFmtpLine:  "packetization-mode=1;level-asymmetry-allowed=1;profile-level-id=42001f",
				RTCPFeedback: videoRTCPFeedback,
			},
			PayloadType: 96, // Chrome v110 - PayloadType: 102
		},
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeH264,
				ClockRate:    90000,
				SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				RTCPFeedback: videoRTCPFeedback,
			},
			PayloadType: 97, // Chrome v110 - PayloadType: 106
		},
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeH264,
				ClockRate:    90000,
				SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640032",
				RTCPFeedback: videoRTCPFeedback,
			},
			PayloadType: 98, // Chrome v110 - PayloadType: 112
		},
		// macOS Safari 15.1
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeH265,
				ClockRate:    90000,
				RTCPFeedback: videoRTCPFeedback,
			},
			PayloadType: 100,
		},
		// Chrome 113+, Firefox 136+, Safari 18.4+
		{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeAV1,
				ClockRate:    90000,
				RTCPFeedback: videoRTCPFeedback,
			},
			PayloadType: 105,
		},
	} {
		if err := m.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
			return err
		}
	}

	return nil
}
