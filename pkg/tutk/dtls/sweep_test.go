package dtls

import (
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

func discoReply() []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint16(b[8:], cmdDiscoRes)
	return tutk.TransCodeBlob(b)
}

func TestSweepPortsFindsCameraPort(t *testing.T) {
	// The camera answers discovery only on its own port.
	cam, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer cam.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			_, from, err := cam.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = cam.WriteToUDP([]byte("not a reply"), from)
			_, _ = cam.WriteToUDP(discoReply(), from)
		}
	}()

	want := cam.LocalAddr().(*net.UDPAddr).Port
	lo, hi := max(want-300, 1024), min(want+300, 65536)
	got, err := sweepPorts(net.IPv4(127, 0, 0, 1), [][]byte{[]byte("probe")}, lo, hi, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("port = %d, want %d", got, want)
	}
}

func TestIsDiscoReply(t *testing.T) {
	cc51 := make([]byte, packetSizeCC51)
	copy(cc51, magicCC51)
	binary.LittleEndian.PutUint16(cc51[4:], cmdDiscoCC51)
	for name, tc := range map[string]struct {
		b    []byte
		want bool
	}{
		"iotc": {discoReply(), true},
		"cc51": {cc51, true},
		"junk": {[]byte("not a reply"), false},
		"none": {nil, false},
	} {
		if got := isDiscoReply(tc.b); got != tc.want {
			t.Errorf("%s: isDiscoReply = %v, want %v", name, got, tc.want)
		}
	}
}

func TestFindPortOneSweepThenBackoff(t *testing.T) {
	// Dials at the same time share one sweep; after it finds nothing,
	// the next dial does not sweep again.
	var sweeps atomic.Int32
	prev := sweepFn
	sweepFn = func(net.IP, [][]byte, int, int, time.Duration) (int, error) {
		sweeps.Add(1)
		time.Sleep(100 * time.Millisecond)
		return 0, errors.New("nothing")
	}
	t.Cleanup(func() { sweepFn = prev })

	ip := net.IPv4(192, 0, 2, 10)
	key := sweepKey(ip, "UIDBACKOFF")
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := findPort(key, ip, nil, false); err == nil {
				t.Error("findPort found a port")
			}
		})
	}
	wg.Wait()
	if _, err := findPort(key, ip, nil, false); !errors.Is(err, errSweepBackoff) {
		t.Errorf("err = %v, want errSweepBackoff", err)
	}
	if n := sweeps.Load(); n != 1 {
		t.Errorf("%d sweeps, want 1", n)
	}
}

func TestFindPortKeepsFoundPort(t *testing.T) {
	var sweeps atomic.Int32
	prev := sweepFn
	sweepFn = func(net.IP, [][]byte, int, int, time.Duration) (int, error) {
		sweeps.Add(1)
		return 52380, nil
	}
	t.Cleanup(func() { sweepFn = prev })

	ip := net.IPv4(192, 0, 2, 11)
	key := sweepKey(ip, "UIDFOUND")
	if p, err := findPort(key, ip, nil, false); err != nil || p != 52380 {
		t.Fatalf("findPort = %d, %v", p, err)
	}
	if p := knownPort(key); p != 52380 {
		t.Errorf("knownPort = %d, want 52380", p)
	}
	// A stale port (camera rebooted) is dropped and swept for again.
	forgetPort(key, 52380)
	if p := knownPort(key); p != 0 {
		t.Errorf("knownPort = %d after forget", p)
	}
	if _, err := findPort(key, ip, nil, false); err != nil {
		t.Fatal(err)
	}
	if n := sweeps.Load(); n != 2 {
		t.Errorf("%d sweeps, want 2", n)
	}
}

// fakeSweepCamera answers IOTC discovery and the session request on its
// own port only.
func fakeSweepCamera(t *testing.T) int {
	t.Helper()
	cam, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cam.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := cam.ReadFromUDP(buf)
			if err != nil {
				return
			}
			req := tutk.ReverseTransCodeBlob(buf[:n])
			if len(req) < 16 {
				continue
			}
			res := make([]byte, 24)
			switch binary.LittleEndian.Uint16(req[8:]) {
			case cmdDiscoReq:
				binary.LittleEndian.PutUint16(res[8:], cmdDiscoRes)
			case cmdSessionReq:
				binary.LittleEndian.PutUint16(res[8:], cmdSessionRes)
			default:
				continue
			}
			_, _ = cam.WriteToUDP(tutk.TransCodeBlob(res), from)
		}
	}()
	return cam.LocalAddr().(*net.UDPAddr).Port
}

func deadPort(t *testing.T) int {
	t.Helper()
	l, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.LocalAddr().(*net.UDPAddr).Port
}

func TestDiscoverSweepsThenReusesPort(t *testing.T) {
	camPort := fakeSweepCamera(t)
	lan := deadPort(t)
	prevLo, prevHi := sweepLo, sweepHi
	sweepLo, sweepHi = max(camPort-300, 1024), min(camPort+300, 65536)
	t.Cleanup(func() { sweepLo, sweepHi = prevLo, prevHi })

	dial := func() *DTLSConn {
		udp, err := net.ListenUDP("udp", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { udp.Close() })
		return &DTLSConn{conn: udp, addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: lan}, uid: "UIDDISCOVER"}
	}

	c := dial()
	if err := c.discover(true, false); err != nil {
		t.Fatal(err)
	}
	if got := c.remoteAddr().Port; got != camPort {
		t.Fatalf("connected to port %d, want %d", got, camPort)
	}

	// The next dial goes to the port found, with no sweep and no wait
	// on the LAN search port.
	start := time.Now()
	c = dial()
	if err := c.discover(true, false); err != nil {
		t.Fatal(err)
	}
	if got := c.remoteAddr().Port; got != camPort {
		t.Errorf("second dial on port %d, want %d", got, camPort)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("second dial took %s", d)
	}
}
