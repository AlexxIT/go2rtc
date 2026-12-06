package core

import (
	"crypto/rand"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	BufferSize      = 64 * 1024 // 64K
	ConnDialTimeout = 5 * time.Second
	ConnDeadline    = 5 * time.Second
	ProbeTimeout    = 5 * time.Second
)

// Now90000 - timestamp for Video (clock rate = 90000 samples per second)
func Now90000() uint32 {
	return uint32(time.Duration(time.Now().UnixNano()) * 90000 / time.Second)
}

const symbols = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_"

// RandString base10 - numbers, base16 - hex, base36 - digits+letters
// base64 - URL safe symbols, base0 - crypto random
func RandString(size, base byte) string {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	if base == 0 {
		return string(b)
	}
	for i := byte(0); i < size; i++ {
		b[i] = symbols[b[i]%base]
	}
	return string(b)
}

func Before(s, sep string) string {
	if i := strings.Index(s, sep); i > 0 {
		return s[:i]
	}
	return s
}

func Between(s, sub1, sub2 string) string {
	i := strings.Index(s, sub1)
	if i < 0 {
		return ""
	}
	s = s[i+len(sub1):]

	if i = strings.Index(s, sub2); i >= 0 {
		return s[:i]
	}

	return s
}

// TrimStartCode removes a leading Annex B start code from a NAL unit.
// Some cameras put one before each parameter set in the SDP fmtp line, even
// though RFC 6184 and RFC 7798 define those fields as bare NAL units.
// Minimal H264 SPS - 6 bytes, PPS - 3 bytes, so ">= 4" is safe check.
func TrimStartCode(b []byte) []byte {
	if len(b) >= 4 && b[0] == 0 && b[1] == 0 {
		if b[2] == 1 {
			return b[3:]
		}
		if b[2] == 0 && b[3] == 1 {
			return b[4:]
		}
	}
	return b
}

func Atoi(s string) (i int) {
	if s != "" {
		i, _ = strconv.Atoi(s)
	}
	return
}

// ParseByte - fast parsing string to byte function
func ParseByte(s string) (b byte) {
	for i, ch := range []byte(s) {
		ch -= '0'
		if ch > 9 {
			return 0
		}
		if i > 0 {
			b *= 10
		}
		b += ch
	}
	return
}

func Assert(ok bool) {
	if !ok {
		_, file, line, _ := runtime.Caller(1)
		panic(file + ":" + strconv.Itoa(line))
	}
}

func Caller() string {
	_, file, line, _ := runtime.Caller(1)
	return file + ":" + strconv.Itoa(line)
}

func ParseDuration(s string, def time.Duration) time.Duration {
	if s != "" {
		if i, err := strconv.Atoi(s); err == nil {
			return time.Duration(i) * time.Second
		}
		if d, err := time.ParseDuration(s); err == nil {
			return d
		}
	}
	return def
}
