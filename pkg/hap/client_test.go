package hap

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"testing"
)

// packetConn never combines packets in a Read call.
type packetConn struct {
	net.Conn
	packets []string
}

func (c *packetConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for len(c.packets) != 0 {
		n := copy(b, c.packets[0])
		c.packets[0] = c.packets[0][n:]
		if c.packets[0] == "" {
			c.packets = c.packets[1:]
		}
		if n != 0 {
			return n, nil
		}
	}
	return 0, io.EOF
}

func (c *packetConn) Write(b []byte) (int, error) {
	return len(b), nil
}

func TestGetAccessoriesChunked(t *testing.T) {
	for _, size := range []int{16, 4096} {
		t.Run(fmt.Sprintf("buffer=%d", size), func(t *testing.T) {
			conn := &packetConn{packets: []string{
				"HTTP/1.1 200 OK\r\nContent-Type: application/hap+json\r\nTransfer-Encoding: chunked\r\n\r\n" +
					"1b\r\n{\"accessories\":[{\"aid\":1}]}\r\n",
				// Last chunk in a separate packet.
				"0\r\n\r\n",
				"HTTP/1.1 200 OK\r\nContent-Type: application/hap+json\r\nContent-Length: 27\r\n\r\n" +
					"{\"accessories\":[{\"aid\":2}]}",
			}}
			c := &Client{Conn: conn, reader: bufio.NewReaderSize(conn, size)}

			// The second request must not consume the last chunk of the first response.
			for _, want := range []uint8{1, 2} {
				got, err := c.GetAccessories()
				if err != nil {
					t.Fatal(err)
				}
				if len(got) != 1 || got[0] == nil || got[0].AID != want {
					t.Fatalf("accessories = %v, want one accessory with aid %d", got, want)
				}
			}
		})
	}
}

func TestDeviceHost(t *testing.T) {
	tests := []struct{ address, host string }{
		{"192.168.1.50:51826", "192.168.1.50"},
		{"[fd00::60]:51827", "fd00::60"},
		{"[fe80::1%eth0]:51826", "fe80::1%eth0"},
		{"192.168.1.50", "192.168.1.50"}, // no port
	}
	for _, test := range tests {
		c := &Client{DeviceAddress: test.address}
		require.Equal(t, test.host, c.DeviceHost(), test.address)
	}
}
