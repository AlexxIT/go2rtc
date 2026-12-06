package baichuan

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestUIDDiscoveryCancellationOwnership(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		t.Run(fmt.Sprint(cancelled), func(t *testing.T) {
			conn := listenLoopbackUDP(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finish := cancelUIDDiscovery(ctx, conn)
			if cancelled {
				cancel()
				if err := finish(); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation error = %v", err)
				}
				// A new polling deadline must not undo cancellation after finish.
				if err := conn.SetReadDeadline(time.Now().Add(time.Second)); !errors.Is(err, net.ErrClosed) {
					t.Fatalf("cancelled discovery socket was not closed: %v", err)
				}
				return
			}
			requireNoError(t, conn.SetDeadline(time.Now().Add(-time.Second)))
			requireNoError(t, finish())
			cancel()
			peer := listenLoopbackUDP(t)
			if _, err := peer.WriteToUDP([]byte{71}, conn.LocalAddr().(*net.UDPAddr)); err != nil {
				t.Fatal(err)
			}
			var packet [1]byte
			if _, _, err := conn.ReadFromUDP(packet[:]); err != nil || packet[0] != 71 {
				t.Fatalf("handoff retained cancellation/deadline: packet=%v err=%v", packet, err)
			}
			if _, err := conn.WriteToUDP(packet[:], peer.LocalAddr().(*net.UDPAddr)); err != nil {
				t.Fatalf("handoff retained write deadline: %v", err)
			}
		})
	}
}

func TestUIDBroadcastSelectionToleratesInterfaceAddressErrors(t *testing.T) {
	const flags = net.FlagUp | net.FlagBroadcast
	interfaces := []net.Interface{{Index: 1, Flags: flags}, {Index: 2, Flags: flags}}
	addrErr := errors.New("interface addresses unavailable")
	addrs := func(iface *net.Interface) ([]net.Addr, error) {
		if iface.Index == 1 {
			return nil, addrErr
		}
		return []net.Addr{&net.IPNet{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}}, nil
	}
	local := netip.MustParseAddr("192.0.2.10")
	want := netip.MustParseAddr("192.0.2.255")
	for _, local := range []netip.Addr{{}, local} {
		broadcasts, err := uidInterfaceBroadcasts(local, interfaces, addrs)
		if err != nil || len(broadcasts) != 1 || broadcasts[0] != want {
			t.Fatalf("broadcasts for %v = %v, %v", local, broadcasts, err)
		}
	}
	if broadcasts, err := uidInterfaceBroadcasts(netip.MustParseAddr("198.51.100.10"), interfaces, addrs); len(broadcasts) != 0 || !errors.Is(err, addrErr) {
		t.Fatalf("unmatched local address = %v, %v, want enumeration error", broadcasts, err)
	}
}

func TestUIDRoutedBroadcastOverride(t *testing.T) {
	local := netip.MustParseAddr("192.0.2.211")
	want := netip.MustParseAddr("198.51.100.255")
	broadcasts, err := uidBroadcasts(local, want)
	if err != nil || len(broadcasts) != 1 || broadcasts[0] != want {
		t.Fatalf("unexpected UID broadcast override: %v %v", broadcasts, err)
	}
}

func TestUIDDiscoveryResponseMatchesTransaction(t *testing.T) {
	const clientID int32 = 71
	const transaction uint32 = 29
	payload, err := xml.Marshal(uidEnvelope{Response: &uidResponse{CID: clientID, DID: 83, Rsp: 0}})
	requireNoError(t, err)
	payload = append([]byte(xml.Header), payload...)
	xorUID(payload, payload, transaction)
	packet, err := marshalUIDDiscovery(transaction, payload)
	requireNoError(t, err)
	remote := netip.MustParseAddrPort("203.0.113.67:2015")
	if _, ok := parseUIDResponse(append([]byte(nil), packet...), remote, clientID, transaction+1); ok {
		t.Fatal("accepted UID discovery response for another transaction")
	}
	if _, ok := parseUIDResponse(append([]byte(nil), packet...), remote, clientID+1, transaction); ok {
		t.Fatal("accepted UID discovery response for another client")
	}
	if cameraID, ok := parseUIDResponse(packet, remote, clientID, transaction); !ok || cameraID != 83 {
		t.Fatalf("valid UID response = %d, %t", cameraID, ok)
	}
}

func TestUIDDiscoveryDatagramSize(t *testing.T) {
	for _, size := range []int{uidMTU, uidMTU + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			conn, camera := listenLoopbackUDP(t), listenLoopbackUDP(t)
			const transaction = 29
			payload := []byte(`<P2P><D2C_C_R><cid>71</cid><did>83</did><rsp>0</rsp></D2C_C_R></P2P>`)
			for len(payload) < uidMTU-uidDiscoveryHeader {
				payload = append(payload, ' ')
			}
			xorUID(payload, payload, transaction)
			packet, err := marshalUIDDiscovery(transaction, payload)
			requireNoError(t, err)
			packet = append(packet, make([]byte, size-len(packet))...)
			if _, err = camera.WriteToUDP(packet, conn.LocalAddr().(*net.UDPAddr)); err != nil {
				t.Fatal(err)
			}
			if size > uidMTU {
				// Distinct valid response proves the oversized prefix was ignored.
				valid := []byte(`<P2P><D2C_C_R><cid>71</cid><did>84</did><rsp>0</rsp></D2C_C_R></P2P>`)
				xorUID(valid, valid, transaction)
				packet, _ = marshalUIDDiscovery(transaction, valid)
				if _, err = camera.WriteToUDP(packet, conn.LocalAddr().(*net.UDPAddr)); err != nil {
					t.Fatal(err)
				}
			}
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			b := make([]byte, uidMTU+1)
			n, _, err := readUIDDatagram(conn, b)
			requireNoError(t, err)
			want := int32(83)
			if size > uidMTU {
				want = 84
			}
			remote := netip.MustParseAddrPort("203.0.113.67:2015")
			if id, ok := parseUIDResponse(b[:n], remote, 71, transaction); !ok || id != want {
				t.Fatalf("size %d: camera=%d valid=%t", size, id, ok)
			}
		})
	}
}
