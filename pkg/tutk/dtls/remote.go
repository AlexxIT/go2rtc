package dtls

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// A camera on another network is found with the TUTK servers, which it stays
// connected to. The dial has three steps, all on one socket:
//
//  1. A master server gives the P2P servers of the UID and their public keys.
//  2. Each P2P server gets a key (init) and then the connect request. It
//     sends the request to the camera, which opens its router for the address
//     of our socket, and it gives us the camera's public and LAN address.
//  3. The normal discovery goes to these addresses.
//
// The servers ask for the auth key of the camera, not for a license key. If
// neither router accepts a direct path, the dial fails: relay is not built.
const (
	recordHeadSize = 12

	recordMaster  = 1
	recordInit    = 2
	recordInitRes = 3
	recordData    = 4
	recordOffline = 14

	cmdMasterRes  uint16 = 0x100c
	cmdInitRes    uint16 = 0x0218
	cmdConnectRes uint16 = 0x030d

	remoteEntry   = 80  // first P2P server in the master's reply
	remoteEntries = 108 // size of a server: sockaddr, public key, padding
	derKeySize    = 91  // P-256 public key, PKIX DER

	remoteNAT = 2 // NAT type in the connect request
)

var (
	remoteMaster     = "us-c-master-tutk.iotcplatform.com:10240"
	remoteMasterKey  = parseMasterKey(remoteMasterPEM)
	remoteMasterWait = 3 * time.Second
	remoteWait       = 8 * time.Second
	remoteResend     = 500 * time.Millisecond
)

var errRemoteOffline = errors.New("camera is not connected to the TUTK servers")

const remoteMasterPEM = `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAn8roKGV4ukAPhiOD+Asz
eCXWjBIycEIJplBpiDcNRzfoJLXwLXCYSYsH812HaD5NnzpH7jPh/FAORNXoBkGJ
dnje299ddL7CXU1bCasSAes6FXI1XlLsBOzEW2IdM9DCyhWBx9EUOCgYHA6A+KmG
msfVOXF5eNbT6Nk7fSjGrpRGj6wDuyyhrAPuLw+yMCsyoOVMlNpziBQJqcRO5xrP
3/xHsT9f5ww/udb4+fAIlrGwv4zAkg+D2mm353G9MFoQhvd+odoa8CVrGvsetXul
pfbMkBfvgKTj7UJRb78PJQJj9WmixJc7KDKgqJNGZ1tkMwWdFfYcZH3I3kmlu6mt
hwIDAQAB
-----END PUBLIC KEY-----
`

// remoteUIDs has the cameras whose last session went to a public address.
// Their next dial starts with the servers and does not wait for the LAN.
var (
	remoteMu   sync.Mutex
	remoteUIDs = map[string]bool{}
)

func isRemoteUID(uid string) bool {
	remoteMu.Lock()
	defer remoteMu.Unlock()
	return remoteUIDs[uid]
}

func setRemoteUID(uid string, remote bool) {
	remoteMu.Lock()
	defer remoteMu.Unlock()
	if remote {
		remoteUIDs[uid] = true
	} else {
		delete(remoteUIDs, uid)
	}
}

// p2pServer is one P2P server and our key with it.
type p2pServer struct {
	addr  *net.UDPAddr
	aead  cipher.AEAD
	iv    []byte
	nonce uint16
	init  []byte // init request
	keyID uint32 // from the init reply, 0 before
	found bool   // it gave the camera's addresses
	gone  bool   // it does not have the camera
}

// tryRemote is discoverRemote. It remembers if the camera is on another
// network.
func (c *DTLSConn) tryRemote() error {
	if c.verbose {
		fmt.Fprintf(os.Stderr, "[DTLS] Asking the TUTK servers for the camera\n")
	}
	if err := c.discoverRemote(); err != nil {
		return err
	}
	setRemoteUID(c.uid, !c.addr.IP.IsPrivate())
	return nil
}

// discoverRemote finds the camera with the TUTK servers and runs discovery at
// the addresses that they give.
func (c *DTLSConn) discoverRemote() error {
	if len(c.uid) != 20 {
		return errors.New("remote: the UID is not 20 characters")
	}
	servers, err := c.askMaster()
	if err != nil {
		return err
	}

	c.sid = tutk.GenSessionID()
	// The camera does not answer discovery that has the session ID of the
	// connect request.
	connectSID := tutk.GenSessionID()
	probes := [][]byte{tutk.TransCodeBlob(c.msgDisco(1)), c.msgDiscoCC51(0, 0, false)}
	peers := map[string]*net.UDPAddr{}

	send := func() {
		for _, s := range servers {
			switch {
			case s.gone:
			case s.keyID == 0:
				_, _ = c.conn.WriteToUDP(s.init, s.addr)
			case !s.found:
				_, _ = c.conn.WriteToUDP(s.msgConnect(c.uid, c.authKey, connectSID), s.addr)
			}
		}
		for _, addr := range peers {
			for _, b := range probes {
				_, _ = c.conn.WriteToUDP(b, addr)
			}
		}
	}

	buf := make([]byte, 2048)
	deadline := time.Now().Add(remoteWait)
	next := time.Now()
	for time.Now().Before(deadline) {
		if !time.Now().Before(next) {
			send()
			next = time.Now().Add(remoteResend)
		}
		_ = c.conn.SetReadDeadline(next)
		n, addr, err := c.conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}

		if s := findServer(servers, addr); s != nil {
			keyID, found := s.keyID, s.found
			s.handle(buf[:n], func(peer *net.UDPAddr) {
				if peers[peer.String()] == nil && c.verbose {
					fmt.Fprintf(os.Stderr, "[DTLS] TUTK server %s: camera at %s\n", s.addr, peer)
				}
				peers[peer.String()] = peer
			})
			if allGone(servers) {
				return errRemoteOffline
			}
			if s.keyID != keyID || s.found != found {
				next = time.Now()
			}
			continue
		}
		if knownPeer(peers, addr) && c.discoReply(buf[:n], addr) {
			return c.discoFinish()
		}
	}
	if len(peers) == 0 {
		return errors.New("remote: no reply from the P2P servers")
	}
	return errors.New("remote: the camera does not answer on a direct path")
}

func findServer(servers []*p2pServer, addr *net.UDPAddr) *p2pServer {
	for _, s := range servers {
		if s.addr.IP.Equal(addr.IP) && s.addr.Port == addr.Port {
			return s
		}
	}
	return nil
}

func allGone(servers []*p2pServer) bool {
	for _, s := range servers {
		if !s.gone {
			return false
		}
	}
	return true
}

// knownPeer compares the IP only: a router can give the camera a new port for
// our address.
func knownPeer(peers map[string]*net.UDPAddr, addr *net.UDPAddr) bool {
	for _, p := range peers {
		if p.IP.Equal(addr.IP) {
			return true
		}
	}
	return false
}

// askMaster asks the master servers for the P2P servers of the camera.
func (c *DTLSConn) askMaster() ([]*p2pServer, error) {
	host, port, err := net.SplitHostPort(remoteMaster)
	if err != nil {
		return nil, err
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return nil, fmt.Errorf("remote: %w", err)
	}
	var masters []*net.UDPAddr
	for _, ip := range ips {
		if ip.To4() != nil {
			a, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(ip.String(), port))
			if err != nil {
				return nil, err
			}
			masters = append(masters, a)
		}
	}

	key, iv := randomBytes(16), randomBytes(12)
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	query := msgMaster(c.uid, key, iv)

	buf := make([]byte, 2048)
	deadline := time.Now().Add(remoteMasterWait)
	for time.Now().Before(deadline) {
		for _, a := range masters {
			_, _ = c.conn.WriteToUDP(query, a)
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(remoteResend))
		for {
			n, _, err := c.conn.ReadFromUDP(buf)
			if err != nil {
				break
			}
			msg := openRecord(aead, iv, buf[:n], recordHeadSize)
			if len(msg) < headerSize || binary.LittleEndian.Uint16(msg[8:]) != cmdMasterRes {
				continue
			}
			return c.parseServers(msg)
		}
	}
	return nil, errors.New("remote: no reply from the TUTK master server")
}

func (c *DTLSConn) parseServers(msg []byte) ([]*p2pServer, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(priv.PublicKey())
	if err != nil {
		return nil, err
	}

	var servers []*p2pServer
	for ; len(msg) >= remoteEntry+remoteEntries; msg = msg[remoteEntries:] {
		b := msg[remoteEntry:]
		addr := parseSockaddr(b)
		if addr == nil || binary.LittleEndian.Uint16(b) != 2 {
			break
		}
		aead, err := serverGCM(priv, b[16:16+derKeySize])
		if err != nil {
			return nil, fmt.Errorf("remote: key of the P2P server: %w", err)
		}
		s := &p2pServer{addr: addr, aead: aead, iv: randomBytes(12)}
		s.nonce = binary.LittleEndian.Uint16(randomBytes(2))
		s.init = s.msgInit(c.uid, c.authKey, pub)
		servers = append(servers, s)
	}
	if len(servers) == 0 {
		return nil, errors.New("remote: no P2P server for this camera")
	}
	return servers, nil
}

// serverGCM makes the cipher for a P2P server from its public key.
func serverGCM(priv *ecdh.PrivateKey, der []byte) (cipher.AEAD, error) {
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("unexpected key type %T", k)
	}
	pub, err := ec.ECDH()
	if err != nil {
		return nil, err
	}
	secret, err := priv.ECDH(pub)
	if err != nil {
		return nil, err
	}
	return newGCM(secret[:16])
}

// handle reads a record of the server and calls found for each address of the
// camera.
func (s *p2pServer) handle(rec []byte, found func(*net.UDPAddr)) {
	if len(rec) < recordHeadSize || string(rec[:2]) != magicCC51 {
		return
	}
	switch rec[5] {
	case recordOffline:
		s.gone = !s.found
	case recordInitRes:
		msg := openRecord(s.aead, s.iv, rec, recordHeadSize)
		if len(msg) >= 24 && binary.LittleEndian.Uint16(msg[8:]) == cmdInitRes &&
			binary.LittleEndian.Uint16(msg[16:]) == s.nonce {
			s.keyID = binary.LittleEndian.Uint32(msg[20:])
		}
	case recordData:
		msg := openRecord(s.aead, s.iv, rec, recordHeadSize+4)
		if len(msg) < 72 || binary.LittleEndian.Uint16(msg[8:]) != cmdConnectRes {
			return
		}
		// The public address, then the LAN address.
		for _, b := range [][]byte{msg[40:56], msg[56:72]} {
			if addr := parseSockaddr(b); addr != nil {
				s.found = true
				found(addr)
			}
		}
	}
}

// msgMaster is the request for the P2P servers of uid. It has the key and the
// IV for the reply, and is RSA without padding.
func msgMaster(uid string, key, iv []byte) []byte {
	pub := remoteMasterKey
	m := make([]byte, pub.Size())
	copy(m, "\x04\x02\x1d\x00\x48\x00\x00\x00\x0b\x10\x18\x00")
	copy(m[16:18], randomBytes(2))
	copy(m[20:36], key)
	copy(m[36:48], iv)
	copy(m[48:68], uid)
	copy(m[68:84], "tutk")
	m[84] = 6

	e := big.NewInt(int64(pub.E))
	x := new(big.Int).Exp(new(big.Int).SetBytes(m), e, pub.N)
	return append(recordHead(recordMaster, len(m)), x.FillBytes(m)...)
}

// msgInit gives the server our public key. The IV and the key are not
// encrypted.
func (s *p2pServer) msgInit(uid, authKey string, pub []byte) []byte {
	m := make([]byte, 52)
	copy(m, "\x04\x02\x1d\x00\x24\x00\x00\x00\x17\x02\x24\x00")
	binary.LittleEndian.PutUint16(m[16:], s.nonce)
	copy(m[20:40], uid)
	copy(m[44:52], authKey)

	b := recordHead(recordInit, len(s.iv)+len(pub)+1+len(m)+s.aead.Overhead())
	b = append(b, s.iv...)
	b = append(b, pub...)
	b = append(b, 0)
	return s.aead.Seal(b, s.iv, m, b)
}

// msgConnect asks the server to connect us to the camera.
func (s *p2pServer) msgConnect(uid, authKey string, sid []byte) []byte {
	m := make([]byte, 288)
	copy(m, "\x04\x02\x1d\x00\x10\x01\x00\x00\x40\x02\x34\x00")
	copy(m[16:36], uid)
	copy(m[100:108], sid)
	binary.LittleEndian.PutUint32(m[108:], remoteNAT)
	copy(m[272:280], authKey)

	b := recordHead(recordData, 4+len(m)+s.aead.Overhead())
	b = binary.LittleEndian.AppendUint32(b, s.keyID)
	return s.aead.Seal(b, s.iv, m, b)
}

func recordHead(typ byte, size int) []byte {
	b := make([]byte, recordHeadSize, recordHeadSize+size)
	copy(b, magicCC51)
	b[4], b[5] = 2, typ
	binary.LittleEndian.PutUint16(b[6:], uint16(size))
	return b
}

// openRecord decrypts a record. The first head bytes are not encrypted.
func openRecord(aead cipher.AEAD, iv, rec []byte, head int) []byte {
	if len(rec) < head || !bytes.HasPrefix(rec, []byte(magicCC51)) {
		return nil
	}
	msg, err := aead.Open(nil, iv, rec[head:], rec[:head])
	if err != nil {
		return nil
	}
	return msg
}

// parseSockaddr reads the port and the IPv4 address of a sockaddr_in. The
// family is not checked: the servers leave it 0 for the LAN address.
func parseSockaddr(b []byte) *net.UDPAddr {
	port := binary.BigEndian.Uint16(b[2:])
	ip := net.IPv4(b[4], b[5], b[6], b[7])
	if port == 0 || ip.IsUnspecified() {
		return nil
	}
	return &net.UDPAddr{IP: ip, Port: int(port)}
}

func parseMasterKey(s string) *rsa.PublicKey {
	p, _ := pem.Decode([]byte(s))
	k, err := x509.ParsePKIXPublicKey(p.Bytes)
	if err != nil {
		panic(err)
	}
	return k.(*rsa.PublicKey)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}
