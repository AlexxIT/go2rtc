package xnet

import (
	"bufio"
	"net"
	"sync"
)

// Conn is a connection with a persistent read buffer. Use Reader directly
// only from the goroutine that owns the read side of the connection.
// Writes, deadlines and Close are forwarded to the underlying connection.
type Conn struct {
	net.Conn
	Reader *bufio.Reader

	readMu sync.Mutex
}

func NewConn(conn net.Conn) *Conn {
	return &Conn{Conn: conn, Reader: bufio.NewReader(conn)}
}

func (c *Conn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	return c.Reader.Read(p)
}
