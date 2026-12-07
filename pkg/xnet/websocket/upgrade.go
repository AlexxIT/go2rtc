package websocket

import (
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// handshakeGUID is the fixed protocol identifier used to calculate Sec-WebSocket-Accept.
const handshakeGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Upgrade validates and accepts an HTTP/1.1 WebSocket request. A nil origin
// policy allows requests with no Origin or one matching the request host.
func Upgrade(w http.ResponseWriter, r *http.Request, checkOrigin func(*http.Request) bool) (*Conn, error) {
	reject := func(status int, message string) error {
		http.Error(w, message, status)
		return errors.New(message)
	}

	if r.Method != http.MethodGet || r.ProtoMajor != 1 || r.ProtoMinor < 1 {
		return nil, reject(http.StatusBadRequest, "websocket: invalid HTTP request")
	}

	if !hasToken(r.Header, "Connection", "upgrade") ||
		!hasToken(r.Header, "Upgrade", "websocket") {
		return nil, reject(http.StatusBadRequest, "websocket: invalid upgrade request")
	}

	versions := r.Header.Values("Sec-WebSocket-Version")
	if len(versions) != 1 || versions[0] != websocketVersion {
		w.Header().Set("Sec-WebSocket-Version", websocketVersion)
		return nil, reject(http.StatusBadRequest, "websocket: invalid upgrade request")
	}

	// RFC 6455 §4.2.1 requires a base64-encoded 16-byte client nonce.
	keys := r.Header.Values("Sec-WebSocket-Key")
	if len(keys) != 1 {
		return nil, reject(http.StatusBadRequest, "websocket: invalid key")
	}

	key := keys[0]
	decoded, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(decoded) != handshakeKeySize {
		return nil, reject(http.StatusBadRequest, "websocket: invalid key")
	}

	// RFC 6455 §4.2.1 permits rejecting origins; default to same-host requests.
	if checkOrigin == nil {
		checkOrigin = sameHostOrigin
	}

	if !checkOrigin(r) {
		return nil, reject(http.StatusForbidden, "websocket: origin not allowed")
	}

	// HTTP validation is complete. Hijacking transfers ownership of the
	// connection from net/http to the WebSocket implementation.
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return nil, reject(http.StatusInternalServerError, "websocket: hijacking unsupported")
	}

	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return nil, err
	}

	// Write the response through the hijacked writer and flush it before
	// allowing any WebSocket frames to be sent.
	_, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\n"+
		"Upgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Accept: %s\r\n\r\n", acceptKey(key))
	if err == nil {
		err = rw.Flush()
	}

	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	// net/http may have read beyond the request headers. Keep its reader
	// so any already-buffered frame data remains available.
	return newConn(conn, rw.Reader, false), nil
}

// sameHostOrigin is the default browser-origin check. Native clients often
// omit Origin, so absence alone does not reject the request.
func sameHostOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}

	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// hasToken matches comma-separated HTTP tokens across repeated header
// fields, rather than relying on a case-sensitive whole-value comparison.
func hasToken(h http.Header, name, want string) bool {
	for _, value := range h.Values(name) {
		for token := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), want) {
				return true
			}
		}
	}

	return false
}

// acceptKey binds the response to the client's nonce and protocol GUID
// as specified by RFC 6455 §4.2.2. SHA-1 here is a protocol requirement.
func acceptKey(key string) string {
	hash := sha1.Sum([]byte(key + handshakeGUID))
	return base64.StdEncoding.EncodeToString(hash[:])
}
