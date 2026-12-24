package dtls

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// Some cameras (Floodlight V2, HL_CFL2) never answer discovery on the LAN
// search port 32761, only on their own UDP port, which changes when the
// camera reboots. A sweep sends the discovery probes across the port range
// and takes the source port of the first discovery reply.
//
// The camera answers a direct probe only some of the time, and late, so
// each burst is followed by a read window. A full pass is about 50 s.
const (
	sweepBurst  = 256
	sweepWindow = 200 * time.Millisecond
)

var (
	sweepLo, sweepHi = 1024, 65536
	sweepBudget      = 60 * time.Second
	// sweepBackoff stops a reconnect loop from sweeping a camera again
	// right after a sweep that found nothing.
	sweepBackoff = 10 * time.Minute
)

// sweepFn is sweepPorts; tests replace it.
var sweepFn = sweepPorts

var (
	errSweepBackoff = errors.New("port sweep found nothing recently")
	errNoAddress    = errors.New("no LAN address")
)

type sweepState struct {
	port   int           // port the last sweep found, 0 for none
	failed time.Time     // when the last sweep found nothing
	done   chan struct{} // non-nil while a sweep runs
}

var (
	sweepMu sync.Mutex
	sweeps  = map[string]*sweepState{} // key: sweepKey
)

func sweepKey(ip net.IP, uid string) string {
	return ip.String() + " " + uid
}

// knownPort is the port a sweep found for key, or 0.
func knownPort(key string) int {
	sweepMu.Lock()
	defer sweepMu.Unlock()
	if s := sweeps[key]; s != nil {
		return s.port
	}
	return 0
}

// rememberPort stores a port that the TUTK servers gave.
func rememberPort(key string, port int) {
	sweepMu.Lock()
	defer sweepMu.Unlock()
	if sweeps[key] == nil {
		sweeps[key] = &sweepState{}
	}
	sweeps[key].port = port
}

// forgetPort drops port for key when the camera no longer answers there.
func forgetPort(key string, port int) {
	sweepMu.Lock()
	defer sweepMu.Unlock()
	if s := sweeps[key]; s != nil && s.port == port {
		s.port = 0
	}
}

// failPort drops port for key and holds off the next sweep: the camera
// answered the sweep there but not discovery.
func failPort(key string, port int) {
	sweepMu.Lock()
	defer sweepMu.Unlock()
	if s := sweeps[key]; s != nil && s.port == port {
		s.port, s.failed = 0, time.Now()
	}
}

// findPort sweeps ip for its discovery port. One sweep runs at a time for
// a key; other callers wait for its result.
func findPort(key string, ip net.IP, probes [][]byte, verbose bool) (int, error) {
	sweepMu.Lock()
	s := sweeps[key]
	if s == nil {
		s = &sweepState{}
		sweeps[key] = s
	}
	for s.done != nil {
		done := s.done
		sweepMu.Unlock()
		<-done
		sweepMu.Lock()
	}
	if s.port != 0 {
		port := s.port
		sweepMu.Unlock()
		return port, nil
	}
	if !s.failed.IsZero() && time.Since(s.failed) < sweepBackoff {
		sweepMu.Unlock()
		return 0, errSweepBackoff
	}
	s.done = make(chan struct{})
	sweepMu.Unlock()

	if verbose {
		fmt.Fprintf(os.Stderr, "[DTLS] No discovery reply from %s, sweeping UDP ports %d-%d\n", ip, sweepLo, sweepHi-1)
	}
	start := time.Now()
	port, err := sweepFn(ip, probes, sweepLo, sweepHi, sweepBudget)
	if verbose {
		if err != nil {
			fmt.Fprintf(os.Stderr, "[DTLS] Port sweep of %s: %v (%s)\n", ip, err, time.Since(start).Round(time.Second))
		} else {
			fmt.Fprintf(os.Stderr, "[DTLS] Port sweep of %s found port %d (%s)\n", ip, port, time.Since(start).Round(time.Second))
		}
	}

	sweepMu.Lock()
	defer sweepMu.Unlock()
	if err != nil {
		s.failed = time.Now()
	} else {
		s.port, s.failed = port, time.Time{}
	}
	close(s.done)
	s.done = nil
	return port, err
}

// sweepPorts sends probes to every port of ip in [lo, hi) until a
// discovery reply comes back or budget runs out. Replies arrive on the one
// wildcard socket whatever port they come from, and unread ones stay
// queued, so a late reply is read in a later window.
func sweepPorts(ip net.IP, probes [][]byte, lo, hi int, budget time.Duration) (int, error) {
	udp, err := net.ListenUDP("udp", nil)
	if err != nil {
		return 0, err
	}
	defer udp.Close()

	buf := make([]byte, 2048)
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		for p := lo; p < hi && time.Now().Before(deadline); p += sweepBurst {
			for q := p; q < min(p+sweepBurst, hi); q++ {
				to := &net.UDPAddr{IP: ip, Port: q}
				for _, b := range probes {
					_, _ = udp.WriteToUDP(b, to)
				}
			}
			if port, ok := readDiscoReply(udp, buf, ip, time.Now().Add(sweepWindow)); ok {
				return port, nil
			}
		}
	}
	return 0, fmt.Errorf("port sweep of %s: no discovery reply in %s", ip, budget)
}

// readDiscoReply reads until until for a discovery reply from ip and
// returns its source port.
func readDiscoReply(udp *net.UDPConn, buf []byte, ip net.IP, until time.Time) (int, bool) {
	_ = udp.SetReadDeadline(until)
	for {
		n, addr, err := udp.ReadFromUDP(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return 0, false
			}
			if time.Now().After(until) {
				return 0, false
			}
			continue
		}
		if addr.IP.Equal(ip) && isDiscoReply(buf[:n]) {
			return addr.Port, true
		}
	}
}

func isDiscoReply(b []byte) bool {
	if len(b) >= packetSizeCC51 && string(b[:2]) == magicCC51 {
		return binary.LittleEndian.Uint16(b[4:]) == cmdDiscoCC51
	}
	data := tutk.ReverseTransCodeBlob(b)
	return len(data) >= 16 && binary.LittleEndian.Uint16(data[8:]) == cmdDiscoRes
}

// discover runs discovery at c.addr. With sweep, it first tries the port a
// sweep found before, and sweeps for the port when c.addr does not answer.
// With remote, it asks the TUTK servers when c.addr does not answer, and
// before the sweep: they also know the port.
func (c *DTLSConn) discover(sweep, remote bool) error {
	lan := *c.addr
	if remote && isRemoteUID(c.uid) {
		if c.tryRemote() == nil {
			return nil
		}
		setRemoteUID(c.uid, false)
		c.addr = &net.UDPAddr{IP: lan.IP, Port: lan.Port, Zone: lan.Zone}
	}

	key := sweepKey(lan.IP, c.uid)
	if port := knownPort(key); sweep && port != 0 {
		c.addr.Port = port
		if c.discovery() == nil {
			return nil
		}
		forgetPort(key, port)
		c.addr.Port = lan.Port
	}

	err := errNoAddress
	if lan.IP != nil {
		if err = c.discovery(); err == nil {
			return nil
		}
	}
	if remote {
		rerr := c.tryRemote()
		if rerr == nil {
			if sweep && c.addr.IP.Equal(lan.IP) {
				rememberPort(key, c.addr.Port)
			}
			return nil
		}
		err = fmt.Errorf("%w; %w", err, rerr)
		c.addr = &lan
	}
	if !sweep || lan.IP == nil {
		return err
	}

	probes := [][]byte{tutk.TransCodeBlob(c.msgDisco(1)), c.msgDiscoCC51(0, 0, false)}
	port, serr := findPort(key, c.addr.IP, probes, c.verbose)
	if serr != nil {
		return fmt.Errorf("%w; %w", err, serr)
	}
	c.addr.Port = port
	if err = c.discovery(); err != nil {
		failPort(key, port)
	}
	return err
}
