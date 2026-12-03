package xnet

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"net/url"
	"regexp"
	"strings"
)

// DigestAuth builds an Authorization header for one challenge/response exchange.
// The caller supplies the URI exactly as it appears on the wire (HTTP or RTSP).
// This is a one-shot exchange, not a persistent Digest session.
func DigestAuth(method, uri string, user *url.Userinfo, challenge string) (string, error) {
	if user == nil {
		return "", errors.New("digest: missing credentials")
	}

	params, err := parseDigest(challenge)
	if err != nil {
		return "", err
	}

	realm, ok := params["realm"]
	nonce := params["nonce"]
	if !ok || nonce == "" {
		return "", errors.New("digest: missing realm or nonce")
	}

	// MD5 remains necessary for older cameras. SHA-256 is available for
	// servers that advertise it. Never silently substitute one algorithm.
	algorithm := params["algorithm"]

	var name string
	var sess bool

	if algorithm != "" {
		name, sess = strings.CutSuffix(strings.ToUpper(algorithm), "-SESS")
	} else {
		name = "MD5"
	}

	var h hash.Hash

	switch name {
	case "MD5":
		h = md5.New()
	case "SHA-256":
		h = sha256.New()
	default:
		return "", errors.New("digest: unsupported algorithm: " + algorithm)
	}

	sum := func(s ...string) string {
		h.Reset()
		_, _ = h.Write([]byte(strings.Join(s, ":")))
		return hex.EncodeToString(h.Sum(nil))
	}

	qop := ""
	if options, ok := params["qop"]; ok && options != "" {
		for option := range strings.SplitSeq(options, ",") {
			if strings.EqualFold(strings.TrimSpace(option), "auth") {
				qop = "auth"
				break
			}
		}
		if qop == "" {
			return "", errors.New("digest: unsupported qop: " + options)
		}
	}

	if strings.EqualFold(params["userhash"], "true") {
		return "", errors.New("digest: userhash is not supported")
	}

	var cnonce string
	if qop != "" || sess {
		var b [16]byte
		if _, err = rand.Read(b[:]); err != nil {
			return "", err
		}
		cnonce = hex.EncodeToString(b[:])
	}

	password, _ := user.Password()
	ha1 := sum(user.Username(), realm, password)
	if sess {
		ha1 = sum(ha1, nonce, cnonce)
	}
	ha2 := sum(method, uri)

	header := `Digest username="` + digestEscape(user.Username()) +
		`", realm="` + digestEscape(realm) +
		`", nonce="` + digestEscape(nonce) +
		`", uri="` + digestEscape(uri) + `"`

	if algorithm != "" {
		header += ", algorithm=" + algorithm
	}

	var response string
	if qop != "" {
		nc := "00000001"
		response = sum(ha1, nonce, nc, cnonce, qop, ha2)
		header += ", qop=" + qop + ", nc=" + nc
	} else {
		response = sum(ha1, nonce, ha2)
	}

	if cnonce != "" {
		header += `, cnonce="` + cnonce + `"`
	}

	header += `, response="` + response + `"`

	if opaque, ok := params["opaque"]; ok {
		header += `, opaque="` + digestEscape(opaque) + `"`
	}

	if strings.ContainsAny(header, "\r\n\x00") {
		return "", errors.New("digest: invalid header value")
	}
	return header, nil
}

var digestParam = regexp.MustCompile(`([a-zA-Z]+)=(?:"([^"]*)"|([^,\s"]+))`)

// parseDigest reads Digest authentication parameters, including quoted values
// containing commas. Escaped quotes are not supported.
func parseDigest(s string) (map[string]string, error) {
	scheme, s, _ := strings.Cut(s, " ")
	if !strings.EqualFold(scheme, "Digest") {
		return nil, errors.New("digest: unsupported authentication scheme")
	}

	params := make(map[string]string)
	for _, m := range digestParam.FindAllStringSubmatch(s, -1) {
		params[strings.ToLower(m[1])] = m[2] + m[3]
	}
	return params, nil
}

func digestEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}
