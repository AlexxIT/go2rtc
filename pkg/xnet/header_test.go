package xnet

import (
	"net/textproto"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContentLength(t *testing.T) {
	tests := []struct {
		name    string
		values  []string
		want    int64
		maxSize int64
		wantErr string
	}{
		{name: "missing", want: -1, maxSize: 100},
		{name: "zero", values: []string{"0"}, want: 0, maxSize: 100},
		{name: "valid", values: []string{"42"}, want: 42, maxSize: 100},
		{name: "surrounding whitespace", values: []string{" \t42 \t"}, want: 42, maxSize: 100},
		{name: "identical values", values: []string{"42", "42"}, want: 42, maxSize: 100},
		{name: "identical after trimming", values: []string{"42", " 42 "}, want: 42, maxSize: 100},
		{name: "conflicting values", values: []string{"0", "42"}, maxSize: 100, wantErr: "conflicting Content-Length"},
		{name: "empty", values: []string{""}, maxSize: 100, wantErr: "invalid Content-Length"},
		{name: "malformed", values: []string{"4x"}, maxSize: 100, wantErr: "invalid Content-Length"},
		{name: "negative", values: []string{"-1"}, maxSize: 100, wantErr: "invalid Content-Length"},
		{name: "plus sign", values: []string{"+4"}, maxSize: 100, wantErr: "invalid Content-Length"},
		{name: "overflow", values: []string{"9223372036854775808"}, maxSize: 100, wantErr: "invalid Content-Length"},
		{name: "over limit", values: []string{"101"}, maxSize: 100, wantErr: "Content-Length exceeds 100 bytes"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := make(textproto.MIMEHeader)
			if tt.values != nil {
				header["Content-Length"] = tt.values
			}

			got, err := ContentLength(header, tt.maxSize)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
