package homekit

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/hap"
)

type writeResponseServer struct {
	Server
	char *hap.Character
}

func (s writeResponseServer) GetAccessories(net.Conn) []*hap.Accessory {
	return []*hap.Accessory{{AID: 1, Services: []*hap.Service{{Characters: []*hap.Character{s.char}}}}}
}

func (s writeResponseServer) SetCharacteristic(_ net.Conn, _ uint8, _ uint64, value any) {
	s.char.Value = "accepted:" + value.(string)
}

func TestCharacteristicWriteResponse(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() {
		_ = a.Close()
		_ = b.Close()
	})
	if err := a.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	srv := writeResponseServer{char: &hap.Character{IID: 2}}
	go func() { _ = ServerHandler(srv)(b) }()
	rd := bufio.NewReader(a)
	tests := []struct {
		body string
		code int
	}{
		{`{"characteristics":[{"aid":1,"iid":2,"value":"setup"}]}`, http.StatusNoContent},
		{`{"characteristics":[{"aid":1,"iid":2,"value":"setup","r":true}]}`, http.StatusMultiStatus},
	}
	for _, tt := range tests {
		req, err := http.NewRequest(http.MethodPut, "http://localhost/characteristics", strings.NewReader(tt.body))
		if err != nil {
			t.Fatal(err)
		}
		if err = req.Write(a); err != nil {
			t.Fatal(err)
		}
		res, err := http.ReadResponse(rd, req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != tt.code {
			res.Body.Close()
			t.Fatalf("status = %d, want %d", res.StatusCode, tt.code)
		}
		if tt.code == http.StatusMultiStatus {
			var v struct {
				Characteristics []struct {
					Status *int   `json:"status"`
					Value  string `json:"value"`
				} `json:"characteristics"`
			}
			err = json.NewDecoder(res.Body).Decode(&v)
			if err != nil || len(v.Characteristics) != 1 {
				res.Body.Close()
				t.Fatalf("response = %+v, %v", v, err)
			}
			c := v.Characteristics[0]
			if c.Status == nil || *c.Status != 0 || c.Value != "accepted:setup" {
				res.Body.Close()
				t.Fatalf("invalid write response: %+v", c)
			}
		}
		res.Body.Close()
	}
}
