package wyze

import (
	"encoding/json"
	"testing"
)

func TestCamerasFromDevicesBaseStation(t *testing.T) {
	// Wyze Cam Outdoor (WVOD1) behind its base station (WVODB1), plus a regular camera.
	const data = `[
		{"mac":"AABBCCDDEE01","enr":"camENR0123456789","nickname":"Outdoor","product_model":"WVOD1","product_type":"Camera",
		 "conn_state":1,"parent_device_mac":"AABBCCDDEE00","parent_device_enr":"baseENR012345678",
		 "device_params":{"p2p_id":"UID00000000000000001","ip":"192.168.200.10","dtls":0,"main_device_dtls":1}},
		{"mac":"AABBCCDDEE00","enr":"baseENR012345678","nickname":"Base","product_model":"WVODB1","product_type":"BaseStation",
		 "conn_state":1,"device_params":{"p2p_id":"UID00000000000000001","ip":"192.168.1.20","dtls":1}},
		{"mac":"AABBCCDDEE02","enr":"v3ENR01234567890","nickname":"Cam v3","product_model":"WYZE_CAKP2JFUS","product_type":"Camera",
		 "conn_state":1,"device_params":{"p2p_id":"UID00000000000000002","ip":"192.168.1.30","dtls":1}}
	]`

	var devices []deviceInfo
	if err := json.Unmarshal([]byte(data), &devices); err != nil {
		t.Fatal(err)
	}

	cameras := camerasFromDevices(devices)
	if len(cameras) != 2 {
		t.Fatalf("len(cameras) = %d, want 2", len(cameras))
	}

	outdoor := cameras[0]
	checks := []struct{ name, got, want string }{
		{"IP", outdoor.IP, "192.168.1.20"}, // the base station's LAN IP
		{"ParentMAC", outdoor.ParentMAC, "AABBCCDDEE00"},
		{"ParentENR", outdoor.ParentENR, "baseENR012345678"},
		{"ENR", outdoor.ENR, "camENR0123456789"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("outdoor.%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if outdoor.DTLS != 1 { // main_device_dtls
		t.Errorf("outdoor.DTLS = %d, want 1", outdoor.DTLS)
	}

	v3 := cameras[1]
	if v3.IP != "192.168.1.30" || v3.ParentMAC != "" {
		t.Errorf("v3 = IP %q ParentMAC %q, want IP 192.168.1.30, no parent", v3.IP, v3.ParentMAC)
	}
}
