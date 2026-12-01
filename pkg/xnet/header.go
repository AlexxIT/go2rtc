// Package xnet contains helpers for parsing network protocol headers.
package xnet

import (
	"errors"
	"net/textproto"
	"strconv"
)

// ContentLength returns the Content-Length value, or -1 if the header is absent.
// Conflicting values and invalid or overflowing decimal values are rejected.
func ContentLength(header textproto.MIMEHeader) (int64, error) {
	lengths := header.Values("Content-Length")
	if len(lengths) == 0 {
		return -1, nil
	}

	// Content-Length is the body size in octets (RFC 2326 section 12.14, RFC 9110 section 8.6).
	// Reject conflicting values so the body boundary is unambiguous.
	for _, length := range lengths[1:] {
		if length != lengths[0] {
			return 0, errors.New("conflicting Content-Length headers")
		}
	}

	size, err := strconv.ParseUint(lengths[0], 10, 63)
	if err != nil {
		return 0, errors.New("invalid Content-Length")
	}

	return int64(size), nil
}
