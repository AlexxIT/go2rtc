package streams

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

type positionTestProducer struct {
	motorTestProducer
	pos *[2]int
}

func (p *positionTestProducer) Position() (int, int, error) { return p.pos[0], p.pos[1], nil }

func (p *positionTestProducer) MoveTo(a, e int) error {
	*p.pos = [2]int{a, e}
	return nil
}

func TestPresets(t *testing.T) {
	app.ConfigPath = filepath.Join(t.TempDir(), "go2rtc.yaml")
	if err := os.WriteFile(app.ConfigPath, []byte("streams:\n  cam: presettest:camera\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.ConfigPath, presets = "", nil })

	pos := &[2]int{50, 56}
	HandleFunc("presettest", func(string) (core.Producer, error) {
		p := &positionTestProducer{pos: pos}
		p.done = make(chan struct{})
		p.Medias = []*core.Media{{
			Kind: core.KindVideo, Direction: core.DirectionRecvonly,
			Codecs: []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}},
		}}
		return p, nil
	})
	streams["cam"] = NewStream("presettest:camera")
	t.Cleanup(func() { delete(streams, "cam") })

	if _, err := SavePreset("cam", "door", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	*pos = [2]int{10, 20}
	if err := GotoPreset("cam", "door", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if *pos != [2]int{50, 56} {
		t.Fatalf("at %v after GotoPreset, want [50 56]", *pos)
	}

	b, _ := os.ReadFile(app.ConfigPath)
	if !strings.Contains(string(b), "ptz_presets:\n  cam:\n    door:") || !strings.Contains(string(b), "streams:\n  cam: presettest:camera") {
		t.Fatalf("config:\n%s", b)
	}

	if err := RemovePreset("cam", "door"); err != nil {
		t.Fatal(err)
	}
	if err := GotoPreset("cam", "door", time.Millisecond); err == nil {
		t.Fatal("removed preset still found")
	}
	if b, _ = os.ReadFile(app.ConfigPath); strings.Contains(string(b), "door") {
		t.Fatalf("removed preset still in config:\n%s", b)
	}
}

func TestPresetName(t *testing.T) {
	for _, name := range []string{"door", "kapı", "Preset 1"} {
		if err := checkPresetName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "${HOME}", "a}", "a\nb", strings.Repeat("a", 65)} {
		if checkPresetName(name) == nil {
			t.Errorf("%q accepted", name)
		}
	}
}
