package magic

import (
	"bufio"
	"bytes"
	"os"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/nut"
)

func TestNUT(t *testing.T) {
	b, err := os.ReadFile("../nut/testdata/multi.nut")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Open(bufio.NewReader(bytes.NewReader(b)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(*nut.Producer); !ok {
		t.Fatalf("producer: %T", p)
	}
	if len(p.GetMedias()) != 3 {
		t.Fatalf("medias: %v", p.GetMedias())
	}
	if _, err = Open(bufio.NewReader(bytes.NewReader([]byte("nut/invalid")))); err == nil {
		t.Fatal("accepted invalid signature")
	}
}
