package tutk

import (
	"testing"
)

func TestXXTEADecrypt(t *testing.T) {
	buf := []byte("WERhJxb87WF3zgPa")
	key := []byte("GAgDiwVPg2E4GMke")
	XXTEADecrypt(buf, buf, key)
	if got := string(buf); got != "\xc4\xa6\x2c\xa1\x10\x64\x17\xa5\xda\x02\xe1\x62\xa5\xf0\x62\x71" {
		t.Fatalf("string(buf) = %q, want %q", got, "\xc4\xa6\x2c\xa1\x10\x64\x17\xa5\xda\x02\xe1\x62\xa5\xf0\x62\x71")
	}
}
