package rtmp

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"testing"
)

func TestSetChunkSizeInvalid(t *testing.T) {
	for _, tt := range []struct {
		name    string
		payload []byte
	}{
		{"short", []byte{0, 0, 1}},
		{"long", []byte{0, 0, 0, 128, 0}},
		{"zero", binary.BigEndian.AppendUint32(nil, 0)},
		{"reserved bit", binary.BigEndian.AppendUint32(nil, 0x80000000)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, reader := range []struct {
				name string
				read func(*Conn) error
			}{
				{"message", func(c *Conn) error { _, _, _, err := c.readMessage(); return err }},
				{"commands", (*Conn).ReadCommands},
				{"response", func(c *Conn) error { _, err := c.readResponse(func([]any) bool { return false }); return err }},
				{"play", (*Conn).writePlay},
				{"publish", (*Conn).writePublish},
			} {
				t.Run(reader.name, func(t *testing.T) {
					var buf bytes.Buffer
					w := &Conn{wr: &buf, wrPacketSize: 128}
					if err := w.writeMessage(2, TypeSetPacketSize, 0, tt.payload); err != nil {
						t.Fatal(err)
					}

					c := &Conn{
						rd:           &buf,
						wr:           io.Discard,
						rdPacketSize: 128,
						wrPacketSize: 128,
						chunks:       make(map[byte]*chunk),
					}

					if err := reader.read(c); err != errInvalidChunkSize {
						t.Fatalf("got %v, want %v", err, errInvalidChunkSize)
					}
					if c.rdPacketSize != 128 {
						t.Fatalf("chunk size changed to %d", c.rdPacketSize)
					}
				})
			}
		})
	}
}

func TestSetChunkSizeValid(t *testing.T) {
	for _, oldSize := range []uint32{1, 2, 3, 4, 128} {
		for _, newSize := range []uint32{1, 2, 3, 4, 128, 4096, 0x7FFFFFFF} {
			t.Run(fmt.Sprintf("%d_to_%d", oldSize, newSize), func(t *testing.T) {
				var buf bytes.Buffer
				w := &Conn{wr: &buf, wrPacketSize: oldSize}

				control := binary.BigEndian.AppendUint32(nil, newSize)
				if err := w.writeMessage(2, TypeSetPacketSize, 0, control); err != nil {
					t.Fatal(err)
				}

				w.wrPacketSize = newSize
				payload := bytes.Repeat([]byte{1, 2, 3}, 100)
				if err := w.writeMessage(3, TypeVideo, 42, payload); err != nil {
					t.Fatal(err)
				}

				c := &Conn{
					rd:           &buf,
					rdPacketSize: oldSize,
					chunks:       make(map[byte]*chunk),
				}

				typ, _, data, err := c.readMessage()
				if err != nil || typ != TypeSetPacketSize || !bytes.Equal(data, control) || c.rdPacketSize != newSize {
					t.Fatalf("control: type=%d data=%x size=%d err=%v", typ, data, c.rdPacketSize, err)
				}

				typ, ts, data, err := c.readMessage()
				if err != nil || typ != TypeVideo || ts != 42 || !bytes.Equal(data, payload) || buf.Len() != 0 {
					t.Fatalf("video: type=%d timestamp=%d size=%d remaining=%d err=%v", typ, ts, len(data), buf.Len(), err)
				}
			})
		}
	}
}

func TestSetChunkSizeEmpty(t *testing.T) {
	var buf bytes.Buffer
	w := &Conn{wr: &buf, wrPacketSize: 128}
	if err := w.writeMessage(2, TypeSetPacketSize, 0, nil); err != nil {
		t.Fatal(err)
	}

	c := &Conn{
		rd:           &buf,
		rdPacketSize: 128,
		chunks:       make(map[byte]*chunk),
	}

	typ, _, data, err := c.readMessage()
	if err != nil || typ != TypeSetPacketSize || len(data) != 0 {
		t.Fatalf("type=%d data=%x err=%v", typ, data, err)
	}
	if c.rdPacketSize != 128 {
		t.Fatalf("chunk size changed to %d", c.rdPacketSize)
	}
}

func TestSetChunkSizeTruncated(t *testing.T) {
	var buf bytes.Buffer
	w := &Conn{wr: &buf, wrPacketSize: 128}
	if err := w.writeMessage(2, TypeSetPacketSize, 0, binary.BigEndian.AppendUint32(nil, 4096)); err != nil {
		t.Fatal(err)
	}
	buf.Truncate(buf.Len() - 1)

	c := &Conn{
		rd:           &buf,
		rdPacketSize: 128,
		chunks:       make(map[byte]*chunk),
	}

	if _, _, _, err := c.readMessage(); err != io.ErrUnexpectedEOF {
		t.Fatalf("got %v, want %v", err, io.ErrUnexpectedEOF)
	}
	if c.rdPacketSize != 128 {
		t.Fatalf("chunk size changed to %d", c.rdPacketSize)
	}
}
