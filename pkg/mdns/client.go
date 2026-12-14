package mdns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xnet"
)

const (
	ServiceDNSSD = "_services._dns-sd._udp.local."
	ServiceHAP   = "_hap._tcp.local." // HomeKit Accessory Protocol
)

type ServiceEntry struct {
	Name string            `json:"name,omitempty"`
	IP   net.IP            `json:"ip,omitempty"`
	Port uint16            `json:"port,omitempty"`
	Info map[string]string `json:"info,omitempty"`
}

func (e *ServiceEntry) String() string {
	b, err := json.Marshal(e)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func (e *ServiceEntry) TXT() []string {
	var txt []string
	for k, v := range e.Info {
		txt = append(txt, k+"="+v)
	}
	return txt
}

func (e *ServiceEntry) Complete() bool {
	return e.IP != nil && e.Port > 0 && e.Info != nil
}

func (e *ServiceEntry) Addr() string {
	return fmt.Sprintf("%s:%d", e.IP, e.Port)
}

func (e *ServiceEntry) Host(service string) string {
	return e.name() + "." + strings.TrimRight(service, ".")
}

func (e *ServiceEntry) name() string {
	b := []byte(e.Name)
	for i, c := range b {
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' {
			continue
		}
		b[i] = '-'
	}
	return string(b)
}

var MulticastAddr = &net.UDPAddr{
	IP:   net.IP{224, 0, 0, 251},
	Port: 5353,
}

const sendTimeout = time.Millisecond * 505
const respTimeout = time.Second * 3
const mdnsReceiveSize = 9000 // Room for a full-sized mDNS datagram (RFC 6762, Section 17).

// BasicDiscovery - default golang Multicast UDP listener.
// Does not work well with multiple interfaces.
func BasicDiscovery(service string, onentry func(*ServiceEntry) bool) error {
	conn, err := net.ListenMulticastUDP("udp4", nil, MulticastAddr)
	if err != nil {
		return err
	}

	b := Browser{
		Service:     service,
		Addr:        MulticastAddr,
		Recv:        conn,
		Sends:       []net.PacketConn{conn},
		RecvTimeout: respTimeout,
		SendTimeout: sendTimeout,
	}

	defer b.Close()

	return b.Browse(onentry)
}

// Discovery - better discovery version. Works well with multiple interfaces.
func Discovery(service string, onentry func(*ServiceEntry) bool) error {
	return discoveryContext(context.Background(), service, onentry)
}

func discoveryContext(ctx context.Context, service string, onentry func(*ServiceEntry) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b := Browser{
		Service:     service,
		Addr:        MulticastAddr,
		RecvTimeout: respTimeout,
		SendTimeout: sendTimeout,
	}

	if err := b.ListenMulticastUDP(); err != nil {
		return err
	}

	defer b.Close()
	stop := context.AfterFunc(ctx, func() { _ = b.Close() })
	defer stop()

	err := b.Browse(onentry)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Query - direct Discovery request on device IP-address. Works even over VPN.
func Query(host, service string) (entry *ServiceEntry, err error) {
	return queryContext(context.Background(), host, service)
}

func queryContext(ctx context.Context, host, service string) (entry *ServiceEntry, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	conn, err := net.ListenPacket("udp4", ":0") // shouldn't use ":5353"
	if err != nil {
		return
	}

	br := Browser{
		Service: service,
		Addr: &net.UDPAddr{
			IP:   net.ParseIP(host),
			Port: 5353,
		},
		Recv:        conn,
		Sends:       []net.PacketConn{conn},
		SendTimeout: time.Millisecond * 255,
		RecvTimeout: time.Second,
	}

	defer br.Close()
	stop := context.AfterFunc(ctx, func() { _ = br.Close() })
	defer stop()

	err = br.Browse(func(en *ServiceEntry) bool {
		entry = en
		return en.Complete()
	})
	if ctx.Err() != nil {
		err = ctx.Err()
	}

	return
}

// QueryOrDiscovery - useful if we know previous device host and want
// to update port or any other information. Will work even over VPN.
func QueryOrDiscovery(host, service string, onentry func(*ServiceEntry) bool) error {
	return QueryOrDiscoveryContext(context.Background(), host, service, onentry)
}

func QueryOrDiscoveryContext(ctx context.Context, host, service string, onentry func(*ServiceEntry) bool) error {
	entry, _ := queryContext(ctx, host, service)
	if err := ctx.Err(); err != nil {
		return err
	}
	if entry != nil && onentry(entry) {
		return nil
	}

	return discoveryContext(ctx, service, onentry)
}

type Browser struct {
	Service string

	Addr  net.Addr
	Nets  []*net.IPNet
	Recv  net.PacketConn
	Sends []net.PacketConn

	RecvTimeout time.Duration
	SendTimeout time.Duration
}

// ListenMulticastUDP - creates multiple senders socket (each for IP4 interface).
// And one receiver with multicast membership for each sender.
// Receiver will get multicast responses on senders requests.
func (b *Browser) ListenMulticastUDP() error {
	// 1. Collect IPv4 interfaces
	nets, err := xnet.IPNets(nil)
	if err != nil {
		return err
	}

	// 2. Create senders
	lc1 := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			return c.Control(func(fd uintptr) {
				// 1. Allow multicast UDP to listen concurrently across multiple listeners
				_ = SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			})
		},
	}

	ctx := context.Background()

	bindErrs := []error{errors.New("no interfaces for listen")}

	for _, ipn := range nets {
		conn, err := lc1.ListenPacket(ctx, "udp4", ipn.IP.String()+":5353") // same port important
		if err != nil {
			bindErrs = append(bindErrs, fmt.Errorf("%s: %w", ipn.IP, err))
			continue
		}
		b.Nets = append(b.Nets, ipn)
		b.Sends = append(b.Sends, conn)
	}

	if b.Sends == nil {
		return errors.Join(bindErrs...)
	}

	// 3. Create receiver
	lc2 := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			return c.Control(func(fd uintptr) {
				// 1. Allow multicast UDP to listen concurrently across multiple listeners
				_ = SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)

				// 2. Disable loop responses
				_ = SetsockoptInt(fd, syscall.IPPROTO_IP, syscall.IP_MULTICAST_LOOP, 0)

				// 3. Allow receive multicast responses on all this addresses
				mreq := &syscall.IPMreq{
					Multiaddr: [4]byte{224, 0, 0, 251},
				}
				_ = SetsockoptIPMreq(fd, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, mreq)

				for _, send := range b.Sends {
					addr := send.LocalAddr().(*net.UDPAddr)
					mreq.Interface = [4]byte(addr.IP.To4())
					_ = SetsockoptIPMreq(fd, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, mreq)
				}
			})
		},
	}

	b.Recv, err = lc2.ListenPacket(ctx, "udp4", ":5353")
	if err != nil {
		_ = b.Close()
		b.Nets = nil
		b.Sends = nil
	}

	return err
}

func (b *Browser) Browse(onentry func(*ServiceEntry) bool) error {
	query, err := packDNSQuery(b.Service)
	if err != nil {
		return err
	}

	if err = b.Recv.SetDeadline(time.Now().Add(b.RecvTimeout)); err != nil {
		return err
	}

	go func() {
		for {
			for _, send := range b.Sends {
				if _, err := send.WriteTo(query, b.Addr); err != nil {
					return
				}
			}
			time.Sleep(b.SendTimeout)
		}
	}()

	service := absoluteDNSName(b.Service)
	seen := make(map[string]struct{})

	buf := make([]byte, mdnsReceiveSize)
	for {
		// in the Hass docker network can receive same msg from different address
		n, addr, err := b.Recv.ReadFrom(buf)
		if err != nil {
			break
		}

		msg, err := unpackDNSMessage(buf[:n])
		if err != nil || msg.flags&dnsFlagQR == 0 {
			continue
		}

		for _, answer := range msg.answers {
			// A zero TTL signals a goodbye (RFC 6762, Section 10.1).
			if answer.typ != dnsTypePTR || answer.ttl == 0 || !equalDNSName(answer.name, service) {
				continue
			}

			key := foldDNSName(answer.ptr)
			if _, ok := seen[key]; ok {
				continue
			}

			entry := newServiceEntry(msg, answer.ptr, addr.(*net.UDPAddr).IP)
			if entry.Complete() {
				seen[key] = struct{}{}
			}

			if onentry(entry) {
				return nil
			}
		}
	}

	return nil
}

func (b *Browser) Close() error {
	if b.Recv != nil {
		_ = b.Recv.Close()
	}
	for _, send := range b.Sends {
		_ = send.Close()
	}
	return nil
}

func newServiceEntry(msg *dnsMessage, ptr string, senderIP net.IP) *ServiceEntry {
	// PTR ptr=SomeName._hap._tcp.local. hdr=_hap._tcp.local.
	// TXT txt=...                       hdr=SomeName._hap._tcp.local.
	// SRV target=SomeName.local.        hdr=SomeName._hap._tcp.local.
	// A   a=192.168.1.123               hdr=SomeName.local.

	// The first label of the PTR target contains the entire instance name.
	entry := &ServiceEntry{Name: firstDNSLabel(ptr)}
	sections := [][]dnsRecord{msg.answers, msg.authority, msg.extra}

	if txt := findDNSRecord(sections, dnsTypeTXT, ptr); txt != nil {
		// An empty TXT record still counts as received for Complete.
		entry.Info = make(map[string]string, len(txt.txt))
		for _, text := range txt.txt {
			// DNS-SD encodes an empty TXT record as one empty string (RFC 6763).
			if text == "" {
				continue
			}
			key, value, _ := strings.Cut(text, "=")
			entry.Info[key] = value
		}
	}

	srv := findDNSRecord(sections, dnsTypeSRV, ptr)
	if srv == nil {
		return entry
	}
	entry.Port = srv.port

	for _, records := range sections {
		for _, address := range records {
			// A zero TTL signals a goodbye (RFC 6762, Section 10.1).
			if address.typ != dnsTypeA || address.ttl == 0 || !equalDNSName(address.name, srv.target) {
				continue
			}
			// Prefer the sender's address and fall back to the first match.
			if entry.IP == nil || senderIP.Equal(address.ip) {
				entry.IP = address.ip
			}
		}
	}

	return entry
}

func findDNSRecord(sections [][]dnsRecord, typ uint16, name string) *dnsRecord {
	for _, records := range sections {
		for i := range records {
			record := &records[i]
			// A zero TTL signals a goodbye (RFC 6762, Section 10.1).
			if record.typ == typ && record.ttl != 0 && equalDNSName(record.name, name) {
				return record
			}
		}
	}
	return nil
}
