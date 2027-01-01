package homekit

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/stretchr/testify/require"
)

type fakeServer struct {
	sets   []any
	events []string
}

func (f *fakeServer) GetPair(string) []byte                         { return nil }
func (f *fakeServer) AddPair(string, []byte, byte)                  {}
func (f *fakeServer) DelPair(string)                                {}
func (f *fakeServer) GetAccessories(net.Conn) []*hap.Accessory      { return nil }
func (f *fakeServer) GetCharacteristic(net.Conn, uint8, uint64) any { return nil }
func (f *fakeServer) GetImage(net.Conn, int, int) []byte            { return nil }
func (f *fakeServer) SetCharacteristic(_ net.Conn, _ uint8, _ uint64, v any) {
	f.sets = append(f.sets, v)
}
func (f *fakeServer) SetEvent(_ net.Conn, _ uint8, iid uint64, on bool) {
	if on {
		f.events = append(f.events, "on")
	} else {
		f.events = append(f.events, "off")
	}
}

func TestPutCharacteristicsEvents(t *testing.T) {
	f := &fakeServer{}
	a, b := net.Pipe()
	go func() { _ = ServerHandler(f)(a) }()

	body := `{"characteristics":[{"aid":1,"iid":10,"ev":true},{"aid":1,"iid":11,"ev":false},{"aid":1,"iid":12,"value":1}]}`
	req, _ := http.NewRequest("PUT", "http://x"+hap.PathCharacteristics, strings.NewReader(body))
	require.NoError(t, req.Write(b))

	res, err := http.ReadResponse(bufio.NewReader(b), req)
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, res.StatusCode)

	require.Equal(t, []string{"on", "off"}, f.events)
	require.Equal(t, []any{float64(1)}, f.sets, "subscription-only items must not reach SetCharacteristic")

	_ = b.Close()
	_ = a.Close()
}
