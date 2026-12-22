package wyze

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSetAuthIsUsedByGetCameraList(t *testing.T) {
	var sent map[string]any
	c := NewCloud("", "")
	c.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Errorf("request body: %v", err)
		}
		body := `{"code":"1","data":{"device_list":[
			{"nickname":"Garden Cam","product_model":"HL_CAM4","product_type":"Camera","device_params":{"ip":"192.0.2.10","dtls":1}},
			{"nickname":"Roof Duo","product_model":"GW_DUO","product_type":"Camera","device_params":{}}
		]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})}

	c.SetAuth("token-1", "phone-1")
	cams, err := c.GetCameraList()
	if err != nil {
		t.Fatal(err)
	}

	if sent["access_token"] != "token-1" || sent["phone_id"] != "phone-1" {
		t.Fatalf("sent %v", sent)
	}
	if len(cams) != 1 || cams[0].Nickname != "Garden Cam" {
		t.Fatalf("cameras %v", cams)
	}
}
