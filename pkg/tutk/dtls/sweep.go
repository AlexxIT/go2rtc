package dtls

import (
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// SweepHit is one port that answered a discovery frame, and which protocol
// answered ("cc51" or "iotc").
type SweepHit struct {
	Port  int
	Proto string
}

// SweepCC51 finds a camera's TUTK session port when LAN broadcast discovery
// cannot reach it (for example, a client on another subnet). Like discovery,
// it sends both the signed CC51 discovery frame and the IOTC discovery frame,
// once each to every port in ports, at most pps ports per second (1000 when
// pps <= 0), waits grace for late answers, and returns every source port that
// answered. It never completes a handshake. host must be an IP address.
func SweepCC51(host, uid, authKey string, ports []int, pps int, grace time.Duration) ([]SweepHit, error) {
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, errors.New("dtls: sweep needs an IP address")
	}
	udp, err := net.ListenUDP("udp", nil)
	if err != nil {
		return nil, err
	}
	defer udp.Close()

	c := &DTLSConn{uid: uid, authKey: authKey, sid: tutk.GenSessionID()}
	pktCC51 := c.msgDiscoCC51(0, 0, false)
	pktIOTC := tutk.TransCodeBlob(c.msgDisco(1))

	var mu sync.Mutex
	seen := map[SweepHit]bool{}
	var hits []SweepHit
	add := func(h SweepHit) {
		mu.Lock()
		defer mu.Unlock()
		if !seen[h] {
			seen[h] = true
			hits = append(hits, h)
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 2048)
		for {
			n, addr, err := udp.ReadFromUDP(buf)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue // e.g. ICMP port unreachable surfaced as a read error
			}
			if !addr.IP.Equal(ip) {
				continue
			}
			if n >= packetSizeCC51 && string(buf[:2]) == magicCC51 {
				if binary.LittleEndian.Uint16(buf[4:]) == cmdDiscoCC51 {
					add(SweepHit{addr.Port, "cc51"})
				}
				continue
			}
			data := tutk.ReverseTransCodeBlob(buf[:n])
			if len(data) >= 16 && binary.LittleEndian.Uint16(data[8:]) == cmdDiscoRes {
				add(SweepHit{addr.Port, "iotc"})
			}
		}
	}()

	if pps <= 0 {
		pps = 1000
	}
	tick := time.NewTicker(time.Second / time.Duration(pps))
	for _, p := range ports {
		<-tick.C
		dst := &net.UDPAddr{IP: ip, Port: p}
		_, _ = udp.WriteToUDP(pktCC51, dst)
		_, _ = udp.WriteToUDP(pktIOTC, dst)
	}
	tick.Stop()

	time.Sleep(grace)
	_ = udp.Close()
	<-done
	return hits, nil
}
