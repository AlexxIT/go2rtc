package creds

import (
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
)

func AddSecret(value string) {
	if value == "" {
		return
	}

	secretsMu.Lock()
	defer secretsMu.Unlock()

	if slices.Contains(secrets, value) {
		return
	}

	secrets = append(secrets, value)
	secretsReplacer = nil
}

var secrets []string
var secretsMu sync.Mutex
var secretsReplacer *strings.Replacer
var userinfoRegexp *regexp.Regexp
var queryRegexp *regexp.Regexp

func getReplacer() *strings.Replacer {
	secretsMu.Lock()
	defer secretsMu.Unlock()

	if secretsReplacer == nil {
		// longest first, so a secret that contains another secret is masked as a whole
		slices.SortFunc(secrets, func(a, b string) int {
			return len(b) - len(a)
		})

		oldnew := make([]string, 0, 2*len(secrets))
		for _, s := range secrets {
			oldnew = append(oldnew, s, "***")
		}
		secretsReplacer = strings.NewReplacer(oldnew...)
	}

	if userinfoRegexp == nil {
		userinfoRegexp = regexp.MustCompile(`://[` + userinfo + `]+@`)
		queryRegexp = regexp.MustCompile(`(?i)((?:[?&]|\\u0026)(?:` + queryKeys + `)=)` + queryValue)
	}

	return secretsReplacer
}

// Uniform Resource Identifier (URI)
// https://datatracker.ietf.org/doc/html/rfc3986
const (
	unreserved = `A-Za-z0-9-._~`
	subdelims  = `!$&'()*+,;=`
	userinfo   = unreserved + subdelims + `%:`
)

const (
	// Query params that carry credentials in the stream sources
	queryKeys = `password|passwd|pass|pwd|token|access_token|refresh_token|x_token|` +
		`client_secret|client_private|secret|api_key|key|sign|enr`
	// JSON encoder writes &, < and > as \u0026, \u003c and \u003e
	queryValue = `(?:[^&#\s"'\\]|\\u003[ce])+`
)

func SecretString(s string) string {
	re := getReplacer()
	s = userinfoRegexp.ReplaceAllString(s, `://***@`)
	s = queryRegexp.ReplaceAllString(s, `${1}***`)
	return re.Replace(s)
}

func SecretWrite(w io.Writer, s string) (n int, err error) {
	// Replacer.WriteString issues several partial writes on each replacement,
	// but consumers (zerolog, HTTP) expect the whole masked output at once.
	return io.WriteString(w, SecretString(s))
}

func SecretWriter(w io.Writer) io.Writer {
	return &secretWriter{w}
}

type secretWriter struct {
	w io.Writer
}

func (s *secretWriter) Write(b []byte) (int, error) {
	if _, err := SecretWrite(s.w, string(b)); err != nil {
		return 0, err
	}
	return len(b), nil
}

func SecretResponse(w http.ResponseWriter) http.ResponseWriter {
	return &secretResponse{w}
}

type secretResponse struct {
	http.ResponseWriter
}

func (s *secretResponse) Write(b []byte) (int, error) {
	if _, err := SecretWrite(s.ResponseWriter, string(b)); err != nil {
		return 0, err
	}
	return len(b), nil
}
