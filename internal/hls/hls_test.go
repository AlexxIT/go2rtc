package hls

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestAddConsumerError(t *testing.T) {
	streams.HandleFunc("hlsfail", func(string) (core.Producer, error) {
		return nil, errors.New("dial failed")
	})
	_, err := streams.New("hlsfail", "hlsfail:")
	require.NoError(t, err)
	t.Cleanup(func() { streams.Delete("hlsfail") })

	r := httptest.NewRequest("GET", "/api/stream.m3u8?src=hlsfail", nil)
	w := httptest.NewRecorder()
	handlerStream(w, r)
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), "dial failed")
}
