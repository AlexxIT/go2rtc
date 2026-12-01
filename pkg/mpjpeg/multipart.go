package mpjpeg

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"strings"

	"github.com/AlexxIT/go2rtc/pkg/xnet"
)

// Allow large, high-resolution JPEG frames while bounding each part's allocation.
const maxPartSize = 32 << 20 // 32 MiB

func Next(rd *bufio.Reader) (http.Header, []byte, error) {
	// RFC 2046 section 5.1.1 defines multipart boundaries. These camera streams
	// also provide Content-Length for each part, which this reader uses for framing.
	for {
		// search next boundary and skip empty lines
		s, err := rd.ReadString('\n')
		if err != nil {
			return nil, nil, err
		}

		if s == "\r\n" {
			continue
		}

		if !strings.HasPrefix(s, "--") {
			return nil, nil, errors.New("multipart: wrong boundary: " + s)
		}

		// Foscam G2 has a awful implementation of MJPEG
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

	size, err := xnet.ContentLength(header)
	if err != nil {
		return nil, nil, err
	}
	if size <= 0 {
		return nil, nil, errors.New("multipart: empty part")
	}
	if size > maxPartSize {
		return nil, nil, fmt.Errorf("multipart: Content-Length exceeds %d bytes", maxPartSize)
	}

	buf := make([]byte, int(size))
	if _, err = io.ReadFull(rd, buf); err != nil {
		return nil, nil, err
	}

	return http.Header(header), buf, nil
}
