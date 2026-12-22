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
var userinfoRegexp, userinfoLastAtRegexp *regexp.Regexp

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
		// url.Parse splits userinfo at the last @, so a password may contain @
		userinfoLastAtRegexp = regexp.MustCompile(`://[` + userinfo + `@]+@`)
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

func SecretString(s string) string {
	re := getReplacer()
	s = userinfoRegexp.ReplaceAllString(s, `://***@`)
	s = re.Replace(s)
	// after the secrets, so the wider match can't cut a registered secret in half
	return userinfoLastAtRegexp.ReplaceAllString(s, `://***@`)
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
