package nut

import (
	"encoding/binary"
	"io"
	"math"
)

// WriteMetadata writes a global UTF-8 INFO tag after the stream headers and
// before the first frame. Ordinary NUT readers may ignore unknown tags.
func (m *Muxer) WriteMetadata(name, value string) error {
	if m.distance >= 0 || name == "" || len(name) > maxHeader-32 || len(value) > maxHeader-32-len(name) {
		return errInvalid
	}

	// Global scope, no chapter, one tag. Signed -1 (encoded as 2) is UTF-8.
	b := appendFields(nil, 0, 0, 0, 0, 1, uint64(len(name)))
	b = append(b, name...)
	b = appendFields(b, 2, uint64(len(value)))
	b = append(b, value...)
	m.writeHeader(infoCode, b)
	return m.err
}

// ReadMetadata reads initial global UTF-8 INFO tags without consuming a
// media frame or syncpoint, except for the final syncpoint of a speaker-only
// header. Call it after NewDemuxer and before ReadFrame.
// This may wait for the next packet; ordinary track discovery is unchanged.
func (d *Demuxer) ReadMetadata() (map[string]string, error) {
	var tags map[string]string
	budget := 8 << 20

	for {
		b, err := d.rd.Peek(1)
		if err == io.EOF {
			return tags, nil
		}
		if err != nil {
			return nil, err
		}
		if b[0] != 'N' {
			return tags, nil
		}

		b, err = d.rd.Peek(8)
		if err != nil {
			return nil, err
		}
		code := binary.BigEndian.Uint64(b)
		if code == syncCode && len(d.Streams) == 0 {
			_, _ = d.rd.Discard(8)
			b, err = d.readHeader(code)
			if err != nil {
				return nil, err
			}
			return tags, d.parseSyncpoint(b)
		}
		if code != infoCode {
			return tags, nil
		}

		_, _ = d.rd.Discard(8)
		b, err = d.readHeader(infoCode)
		if err != nil {
			return nil, err
		}
		budget -= len(b) + 8
		if budget < 0 {
			return nil, errInvalid
		}

		if tags, err = readMetadata(b, tags); err != nil {
			return nil, err
		}
	}
}

func readMetadata(b []byte, tags map[string]string) (map[string]string, error) {
	f := fieldReader{buf: b}
	stream := f.readUint64(math.MaxUint64)
	chapter := f.readUint64(math.MaxUint64)
	f.skipUint() // chapter_start
	f.skipUint() // chapter_len
	count := f.readUint32(uint32(len(b)))

	// Only global tags are relevant to the whole connection.
	if stream != 0 || chapter != 0 {
		return tags, f.err
	}

	for i := uint32(0); i < count && f.err == nil; i++ {
		name := f.readBytes(f.readUint32(maxHeader))
		// Signed encoding: 0, 1, -1, 2, -2, 3, -3, ...
		typ := f.readUint64(math.MaxUint64)
		switch {
		case typ == 2: // UTF-8
			value := f.readBytes(f.readUint32(maxHeader))
			if f.err == nil {
				if tags == nil {
					tags = make(map[string]string)
				}
				tags[string(name)] = string(value)
			}
		case typ == 4: // typed binary data
			f.readBytes(f.readUint32(maxHeader))
			f.readBytes(f.readUint32(maxHeader))
		case typ >= 6 && typ&1 == 0: // signed integer, timestamp or rational
			f.skipUint()
		}
	}
	return tags, f.err
}
