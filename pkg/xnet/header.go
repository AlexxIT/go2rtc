// Package xnet contains helpers for parsing network protocol headers.
package xnet

import (
	"errors"
	"fmt"
	"net/textproto"
	"strconv"
)

// ContentLength returns the Content-Length value, or -1 if the header is absent.
// Conflicting, invalid, overflowing, and oversized values are rejected.
func ContentLength(header textproto.MIMEHeader, maxSize int64) (int64, error) {
	lengths := header.Values("Content-Length")
	if len(lengths) == 0 {
		return -1, nil
	}

	length := textproto.TrimString(lengths[0])

	// Content-Length is the body size in octets (RFC 2326 section 12.14, RFC 9110 section 8.6).
	// Reject conflicting values so the body boundary is unambiguous.
	for _, value := range lengths[1:] {
		if textproto.TrimString(value) != length {
			return 0, errors.New("conflicting Content-Length headers")
		}
	}

	size, err := strconv.ParseUint(length, 10, 63)
	if err != nil {
		return 0, errors.New("invalid Content-Length")
	}

	if int64(size) > maxSize {
		return 0, fmt.Errorf("Content-Length exceeds %d bytes", maxSize)
	}

	return int64(size), nil
}
