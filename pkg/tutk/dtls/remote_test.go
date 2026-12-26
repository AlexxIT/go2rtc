package dtls

import (
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"
)

const (
	remoteTestUID  = "ABCDEFGHIJKLMNOPQRST"
	remoteTestAuth = "authkey8"
)

// fakeTUTK is a master server, a P2P server and a camera. The camera answers
// discovery only after the P2P server got the connect request, and not with
// the session ID of that request.
type fakeTUTK struct {
	t       *testing.T
	offline bool

	mu         sync.Mutex
	connectSID string

	p2p, cam *net.UDPConn
	p2pKey   *ecdh.PrivateKey
}

func listenLocal(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func serve(c *net.UDPConn, reply func([]byte) []byte) {
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if b := reply(append([]byte(nil), buf[:n]...)); b != nil {
				_, _ = c.WriteToUDP(b, from)
			}
		}
	}()
}

func putSockaddr(b []byte, c *net.UDPConn) {
	a := c.LocalAddr().(*net.UDPAddr)
	b[0] = 2
	binary.BigEndian.PutUint16(b[2:], uint16(a.Port))
	copy(b[4:], a.IP.To4())
}

func newFakeTUTK(t *testing.T, offline bool) *fakeTUTK {
	f := &fakeTUTK{t: t, offline: offline, p2p: listenLocal(t), cam: listenLocal(t)}
	f.p2pKey, _ = ecdh.P256().GenerateKey(rand.Reader)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	master := listenLocal(t)

	prevAddr, prevKey, prevWait := remoteMaster, remoteMasterKey, remoteWait
	remoteMaster, remoteMasterKey, remoteWait = master.LocalAddr().String(), &key.PublicKey, 2*time.Second
	t.Cleanup(func() {
		remoteMaster, remoteMasterKey, remoteWait = prevAddr, prevKey, prevWait
		setRemoteUID(remoteTestUID, false)
	})

	serve(master, func(b []byte) []byte { return f.master(key, b) })
	serve(f.p2p, f.server())
	serve(f.cam, f.camera)
	return f
}

func (f *fakeTUTK) master(key *rsa.PrivateKey, b []byte) []byte {
	x := new(big.Int).Exp(new(big.Int).SetBytes(b[recordHeadSize:]), key.D, key.N)
	m := x.FillBytes(make([]byte, key.Size()))
	if string(m[48:68]) != remoteTestUID {
		f.t.Errorf("master: UID %q", m[48:68])
		return nil
	}
	aead, _ := newGCM(m[20:36])

	res := make([]byte, remoteEntry+remoteEntries+18)
	binary.LittleEndian.PutUint16(res[8:], cmdMasterRes)
	putSockaddr(res[remoteEntry:], f.p2p)
	der, _ := x509.MarshalPKIXPublicKey(f.p2pKey.PublicKey())
	copy(res[remoteEntry+16:], der)

	head := recordHead(recordMaster, len(res)+aead.Overhead())
	return aead.Seal(head, m[36:48], res, head)
}

func (f *fakeTUTK) server() func([]byte) []byte {
	const keyID = 0x1234
	var aead cipher.AEAD
	var iv []byte

	return func(b []byte) []byte {
		if f.offline {
			return append(recordHead(recordOffline, 28), make([]byte, 28)...)
		}
		switch b[5] {
		case recordInit:
			const clear = recordHeadSize + 12 + derKeySize + 1
			iv = b[12:24]
			k, err := x509.ParsePKIXPublicKey(b[24 : 24+derKeySize])
			if err != nil {
				f.t.Error(err)
				return nil
			}
			pub, _ := k.(*ecdsa.PublicKey).ECDH()
			secret, _ := f.p2pKey.ECDH(pub)
			aead, _ = newGCM(secret[:16])
			m := openRecord(aead, iv, b, clear)
			if len(m) != 52 || string(m[20:40]) != remoteTestUID || string(m[44:]) != remoteTestAuth {
				f.t.Errorf("init request: %x", m)
				return nil
			}
			res := make([]byte, 72)
			binary.LittleEndian.PutUint16(res[8:], cmdInitRes)
			copy(res[16:18], m[16:18])
			binary.LittleEndian.PutUint32(res[20:], keyID)
			head := recordHead(recordInitRes, len(res)+aead.Overhead())
			return aead.Seal(head, iv, res, head)

		case recordData:
			m := openRecord(aead, iv, b, recordHeadSize+4)
			if len(m) != 288 || binary.LittleEndian.Uint32(b[12:]) != keyID || string(m[272:280]) != remoteTestAuth {
				f.t.Errorf("connect request: %x", m)
				return nil
			}
			f.mu.Lock()
			f.connectSID = string(m[100:108])
			f.mu.Unlock()

			res := make([]byte, 312)
			binary.LittleEndian.PutUint16(res[8:], cmdConnectRes)
			putSockaddr(res[40:], f.cam)
			head := recordHead(recordData, 4+len(res)+aead.Overhead())
			head = binary.LittleEndian.AppendUint32(head, keyID)
			return aead.Seal(head, iv, res, head)
		}
		return nil
	}
}

func (f *fakeTUTK) camera(b []byte) []byte {
	if len(b) != packetSizeCC51 || string(b[:2]) != magicCC51 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.connectSID == "" || f.connectSID == string(b[16:24]) {
		return nil
	}
	binary.LittleEndian.PutUint16(b[8:], 0xFFFF)
	b[12]++ // sequence
	return b
}

func remoteTestConn(t *testing.T, ip net.IP) *DTLSConn {
	return &DTLSConn{
		conn: listenAny(t), addr: &net.UDPAddr{IP: ip, Port: deadPort(t)},
		uid: remoteTestUID, authKey: remoteTestAuth,
	}
}

func listenAny(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestDiscoverRemote(t *testing.T) {
	f := newFakeTUTK(t, false)
	want := f.cam.LocalAddr().(*net.UDPAddr).Port

	// No LAN address: only the servers know the camera.
	c := remoteTestConn(t, nil)
	if err := c.discover(false, true); err != nil {
		t.Fatal(err)
	}
	if got := c.remoteAddr().Port; got != want || !c.isCC51 {
		t.Fatalf("port = %d, cc51 = %t, want %d", got, c.isCC51, want)
	}

	// The next dial does not wait for the LAN address.
	start := time.Now()
	c = remoteTestConn(t, net.IPv4(127, 0, 0, 1))
	if err := c.discover(false, true); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("second dial took %s", d)
	}
}

func TestDiscoverRemoteOffline(t *testing.T) {
	newFakeTUTK(t, true)
	start := time.Now()
	err := remoteTestConn(t, nil).discover(false, true)
	if !errors.Is(err, errRemoteOffline) {
		t.Errorf("err = %v, want %v", err, errRemoteOffline)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %s", d)
	}
}

func TestDiscoverWithoutRemote(t *testing.T) {
	newFakeTUTK(t, false)
	if err := remoteTestConn(t, nil).discover(false, false); !errors.Is(err, errNoAddress) {
		t.Errorf("err = %v, want %v", err, errNoAddress)
	}
}
