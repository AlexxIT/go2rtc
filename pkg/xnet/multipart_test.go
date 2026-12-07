package xnet

import (
	"bufio"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadMultipartContentLength(t *testing.T) {
	tests := []struct {
		name, headers, data string
		body                []byte
		rest, err           string
	}{
		{"missing", "", "next", nil, "next", "empty part"},
		{"zero", "Content-Length: 0\r\n", "next", nil, "next", "empty part"},
		{"valid", "Content-Length: 4\r\n", "testnext", []byte("test"), "next", ""},
		{"identical lengths", "Content-Length: 4\r\nContent-Length: 4\r\n", "testnext", []byte("test"), "next", ""},
		{"over limit", "Content-Length: 33554433\r\n", "next", nil, "next", "Content-Length exceeds"},
		{"truncated", "Content-Length: 4\r\n", "tes", nil, "", "unexpected EOF"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader("--frame\r\nContent-Type: image/jpeg\r\n" + tt.headers + "\r\n" + tt.data))
			header, body, err := ReadMultipart(r)
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				require.Nil(t, header)
			} else {
				require.NoError(t, err)
				require.Equal(t, "image/jpeg", header.Get("Content-Type"))
			}
			require.Equal(t, tt.body, body)
			rest, err := io.ReadAll(r)
			require.NoError(t, err)
			require.Equal(t, tt.rest, string(rest))
		})
	}
}
