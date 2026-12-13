package xnet

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/textproto"
)

// Limit the allocation for each media part.
const maxPartSize = 32 << 20 // 32 MiB

// ReadMultipart reads one part of a multipart stream with a positive Content-Length.
// It accepts any boundary line beginning with "--", including duplicate boundaries
// sent by some cameras. A boundary line must fit in rd's buffer.
func ReadMultipart(rd *bufio.Reader) (http.Header, []byte, error) {
	for {
		// search next boundary and skip empty lines
		s, err := rd.ReadSlice('\n')
		if err != nil {
			return nil, nil, err
		}

		if string(s) == "\r\n" {
			continue
		}

		if !bytes.HasPrefix(s, []byte("--")) {
			return nil, nil, errors.New("multipart: wrong boundary: " + string(s))
		}

		// Foscam G2 sends duplicate boundaries.
		// https://github.com/AlexxIT/go2rtc/issues/1258
		if b, _ := rd.Peek(2); string(b) == "--" {
			continue
		}

		break
	}

	tp := textproto.NewReader(rd)
	header, err := tp.ReadMIMEHeader()
	if err != nil {
		return nil, nil, err
	}

	size, err := ContentLength(header, maxPartSize)
	if err != nil {
		return nil, nil, err
	}
	if size <= 0 {
		return nil, nil, errors.New("empty part")
	}

	buf := make([]byte, int(size))
	if _, err = io.ReadFull(rd, buf); err != nil {
		return nil, nil, err
	}

	return http.Header(header), buf, nil
}
