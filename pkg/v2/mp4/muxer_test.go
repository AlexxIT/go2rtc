package mp4

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/v2/h264"
	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
	"github.com/AlexxIT/go2rtc/pkg/v2/stream"
	"github.com/pion/rtp"
)

type probe struct {
	Packets []struct {
		PTS      int64
		DTS      int64
		Duration uint32
		Flags    string
	}
	Streams []struct {
		Profile       string
		Width, Height uint16
		TimeBase      string `json:"time_base"`
	}
}

type videoFixture struct {
	raw    [][]byte
	frames []stream.Frame
	probe
}

func loadFixture(t testing.TB, name string) videoFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".h264"))
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f videoFixture
	if err = json.Unmarshal(metadata, &f.probe); err != nil {
		t.Fatal(err)
	}

	r := h26x.NewAnnexB(data)
	var au []byte
	var aud bool
	for nal := r.Next(); nal != nil; nal = r.Next() {
		if nal[0]&31 == 9 {
			if aud {
				f.raw = append(f.raw, au)
				au = nil
			}
			aud = true
			continue
		}
		au, _ = h26x.AppendAVCC(au, nal)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	f.raw = append(f.raw, au)
	if len(f.raw) != len(f.Packets) {
		t.Fatalf("%s has %d access units and %d timestamps", name, len(f.raw), len(f.Packets))
	}

	n := h264.NewNormalizer(nil)
	for i, data := range f.raw {
		ts := uint32(f.Packets[i].PTS) + (math.MaxUint32 - 7000)
		au, err := n.Normalize(h264.AccessUnit{AVCC: data, Timestamp: ts, HasTimestamp: true})
		if err != nil || !au.HasParameterSets {
			t.Fatalf("%s picture %d: %v", name, i, err)
		}
		f.frames = append(f.frames, stream.Frame{Payload: au.AVCC, Timestamp: ts, Metadata: au})
	}
	return f
}

func box(t testing.TB, data []byte, name string) []byte {
	t.Helper()
	i := bytes.Index(data, []byte(name))
	if i < 4 {
		t.Fatalf("missing box %s", name)
	}
	size := int(binary.BigEndian.Uint32(data[i-4:]))
	if size < 8 || i-4+size > len(data) {
		t.Fatalf("invalid size for box %s", name)
	}
	return data[i+4 : i-4+size]
}

type fragmentInfo struct {
	dts      uint64
	cts      int32
	duration uint32
	flags    uint32
}

func inspectFragment(t testing.TB, s Segment) fragmentInfo {
	t.Helper()
	r := box(t, s.Header, "trun")
	d := box(t, s.Header, "tfdt")
	if r[0] != 1 || d[0] != 1 || binary.BigEndian.Uint32(r[4:]) != 1 ||
		int(binary.BigEndian.Uint32(r[8:])) != len(s.Header) ||
		binary.BigEndian.Uint32(r[16:]) != s.sample.size ||
		binary.BigEndian.Uint32(s.Header[len(s.Header)-8:]) != s.sample.size+8 {
		t.Fatal("invalid fragment addressing, size or version")
	}
	return fragmentInfo{binary.BigEndian.Uint64(d[4:]), int32(binary.BigEndian.Uint32(r[24:])),
		binary.BigEndian.Uint32(r[12:]), binary.BigEndian.Uint32(r[20:])}
}

func collect(t testing.TB, options Options, frames []stream.Frame, last uint32) []Segment {
	t.Helper()
	m, err := NewMuxer(options)
	if err != nil {
		t.Fatal(err)
	}
	var out []Segment
	emit := func(s Segment) error { out = append(out, s); return nil }
	for _, frame := range frames {
		if err := m.Push(frame, emit); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Flush(last, emit); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFixtureTimingAndConfiguration(t *testing.T) {
	for _, name := range []string{"baseline", "main", "high", "hrd", "resize"} {
		t.Run(name, func(t *testing.T) {
			f := loadFixture(t, name)
			n := len(f.Packets)
			times := make([]int64, n)
			for i, p := range f.Packets {
				times[i] = p.PTS
			}
			slices.Sort(times)
			if name == "hrd" {
				for i, p := range f.Packets {
					times[i] = p.DTS
				}
			}
			last := f.Packets[n-1].Duration
			segments := collect(t, Options{}, f.frames, last)
			if len(segments) != n+1 || !segments[0].Init {
				t.Fatalf("got %d segments for %d samples", len(segments), n)
			}
			checkInit(t, segments[0])
			config, err := h264.ParseAVCConfig(box(t, segments[0].Header, "avcC"))
			f0 := f.frames[0].Metadata.(h264.AccessUnit)
			if err != nil || !config.Contains(f0) {
				t.Fatalf("initialization lost the active configuration: %v", err)
			}
			info := config.Format()
			want := f.Streams[0]
			profiles := map[string]uint8{"High": 100, "Main": 77, "Constrained Baseline": 66}
			if info.Width != want.Width || info.Height != want.Height || info.Profile != profiles[want.Profile] ||
				info.ChromaFormat != 1 || info.LumaDepth != 8 || info.ChromaDepth != 8 {
				t.Fatalf("wrong decoder format: %+v", info)
			}
			var negative bool
			for i, s := range segments[1:] {
				if s.Init {
					t.Fatalf("repeated identical initialization at %d", i)
				}
				p := f.Packets[i]
				got := inspectFragment(t, s)
				duration := last
				if i+1 < n {
					duration = uint32(times[i+1] - times[i])
				}
				pts := int64(got.dts) + int64(got.cts) + times[0]
				if pts != p.PTS || int64(got.dts)+times[0] != times[i] || got.duration != duration {
					t.Fatalf("sample %d: pts %d want %d, dts %d want %d, duration %d want %d",
						i, pts, p.PTS, int64(got.dts)+times[0], times[i], got.duration, duration)
				}
				if key := got.flags&(1<<16) == 0; key != strings.Contains(p.Flags, "K") {
					t.Fatalf("wrong sync flag on sample %d", i)
				}
				negative = negative || got.cts < 0

				var output bytes.Buffer
				if _, err := s.WriteTo(&output); err != nil {
					t.Fatal(err)
				}
				payload := output.Bytes()[len(s.Header):]
				var wantPayload []byte
				source := h26x.NewAVCC(f.frames[i].Payload)
				for nal := source.Next(); nal != nil; nal = source.Next() {
					if !parameterSet(nal) {
						wantPayload, _ = h26x.AppendAVCC(wantPayload, nal)
					}
				}
				if !bytes.Equal(payload, wantPayload) {
					t.Fatal("avc1 sample changed a non-parameter-set NAL")
				}
				r := h26x.NewAVCC(payload)
				slices := 0
				for nal := r.Next(); nal != nil; nal = r.Next() {
					if parameterSet(nal) {
						t.Fatal("avc1 sample contains a parameter set")
					}
					if nal[0]&31 == 1 || nal[0]&31 == 5 {
						slices++
					}
				}
				if r.Err() != nil || slices != 2 {
					t.Fatalf("avc1 sample lost a slice: %d", slices)
				}
			}
			if (name == "main" || name == "high") && !negative {
				t.Fatal("fixture did not exercise signed composition offsets")
			}
			if os.Getenv("GO2RTC_MP4_FFPROBE") != "" {
				verifyWithFFmpeg(t, name, segments, f, times[0])
			}
		})
	}
}

func verifyWithFFmpeg(t *testing.T, name string, segments []Segment, f videoFixture, origin int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "output.mp4")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range segments {
		if _, err := s.WriteTo(file); err != nil {
			file.Close()
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_packets", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var p probe
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Packets) != len(f.Packets) || len(p.Streams) != 1 || p.Streams[0].Width != f.Streams[0].Width ||
		p.Streams[0].Height != f.Streams[0].Height || p.Streams[0].Profile != f.Streams[0].Profile ||
		p.Streams[0].TimeBase != "1/90000" {
		t.Fatalf("ffprobe observed %d packets and streams %+v", len(p.Packets), p.Streams)
	}
	// FFmpeg's MOV demuxer adds its global dts_shift to reported PTS when
	// a trun has a negative offset. The stored PTS is checked separately.
	var shift int64
	for _, s := range segments[1:] {
		shift = max(shift, -int64(inspectFragment(t, s).cts))
	}
	for i, packet := range p.Packets {
		info := inspectFragment(t, segments[i+1])
		if packet.PTS != f.Packets[i].PTS-origin+shift || strings.Contains(packet.Flags, "K") != strings.Contains(f.Packets[i].Flags, "K") {
			t.Fatalf("ffprobe packet %d: %+v, fragment %+v", i, packet, info)
		}
		if packet.DTS != int64(info.dts) {
			t.Fatalf("ffprobe DTS at packet %d: %+v, fragment %+v", i, packet, info)
		}
		if info.duration == 3600 && name != "baseline" && name != "high" && packet.Duration != info.duration {
			t.Fatalf("ffprobe duration at packet %d: %+v, fragment %+v", i, packet, info)
		}
	}
	want := frameHashes(t, filepath.Join("testdata", name+".h264"))
	got := frameHashes(t, path)
	if len(want) != len(f.frames) || !slices.Equal(got, want) {
		t.Fatalf("decoded frame hashes differ, original %d, fragmented MP4 %d", len(want), len(got))
	}
}

func checkInit(t *testing.T, s Segment) {
	t.Helper()
	box(t, s.Header, "ftyp")
	box(t, s.Header, "moov")
	box(t, s.Header, "mvex")
	if binary.BigEndian.Uint32(box(t, s.Header, "tkhd")[12:]) != trackID ||
		binary.BigEndian.Uint32(box(t, s.Header, "trex")[4:]) != trackID ||
		binary.BigEndian.Uint32(box(t, s.Header, "mdhd")[12:]) != h264.ClockRate {
		t.Fatal("inconsistent initialization track identity or clock")
	}
	for _, name := range []string{"stts", "stsc", "stco"} {
		if binary.BigEndian.Uint32(box(t, s.Header, name)[4:]) != 0 {
			t.Fatalf("fragmented initialization contains samples in %s", name)
		}
	}
}

func frameHashes(t *testing.T, path string) []string {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-xerror", "-i", path, "-map", "0:v:0",
		"-fps_mode", "passthrough", "-f", "framehash", "-hash", "sha256", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("FFmpeg failed: %v\n%s", err, out)
	}
	var hashes []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if i := strings.LastIndexByte(line, ','); i >= 0 && !strings.HasPrefix(line, "#") {
			hashes = append(hashes, strings.TrimSpace(line[i+1:]))
		}
	}
	return hashes
}

func TestConfigurationModes(t *testing.T) {
	base, resize := loadFixture(t, "baseline"), loadFixture(t, "resize")
	frames := append(slices.Clone(base.frames), resize.frames...)
	last := base.frames[len(base.frames)-1].Timestamp + 3600
	start := len(base.frames)
	for i := start; i < len(frames); i++ {
		frames[i].Timestamp += last - resize.frames[0].Timestamp
	}

	for _, mode := range []Mode{MSE, InBand} {
		out := collect(t, Options{Mode: mode}, frames, 3600)
		if len(out) != len(frames)+2 || !out[0].Init || !out[start+1].Init {
			t.Fatalf("mode %d did not precede the new resolution with initialization", mode)
		}
		checkInit(t, out[0])
		checkInit(t, out[start+1])
		previous := inspectFragment(t, out[start])
		current := inspectFragment(t, out[start+2])
		if current.dts != previous.dts+uint64(previous.duration) || current.flags&(1<<16) != 0 {
			t.Fatal("configuration replacement broke the timeline or opened on a dependent sample")
		}
		if mode == InBand {
			box(t, out[start+1].Header, "avc3")
			config, err := h264.ParseAVCConfig(box(t, out[start+1].Header, "avcC"))
			if err != nil || config.Contains(resize.frames[0].Metadata.(h264.AccessUnit)) ||
				!bytes.Equal(out[start+2].sample.data, frames[start].Payload) {
				t.Fatalf("avc3 failed to carry in-band config: %v", err)
			}
		}
		if os.Getenv("GO2RTC_MP4_FFPROBE") != "" {
			// A replacement initialization is consumed separately by MSE.
			// Probe the new initialization with the fragments it describes.
			origin := resize.Packets[0].PTS - int64(current.dts) - int64(current.cts)
			verifyWithFFmpeg(t, "resize", out[start+1:], resize, origin)
		}
	}

	m, _ := NewMuxer(Options{Mode: Fixed})
	emit := func(Segment) error { return nil }
	for _, frame := range frames[:start] {
		if err := m.Push(frame, emit); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Push(frames[start], emit); !errors.Is(err, ErrConfigurationChanged) {
		t.Fatalf("fixed mode returned %v for a different configuration", err)
	}
}

func TestAdditionalParameterSetIDs(t *testing.T) {
	base, alt := loadFixture(t, "baseline"), loadFixture(t, "alt")
	frames := append(slices.Clone(base.frames), alt.frames...)
	first := len(base.frames)
	newStart := frames[first-1].Timestamp + 3600
	for i := first; i < len(frames); i++ {
		frames[i].Timestamp += newStart - alt.frames[0].Timestamp
	}
	known, err := h264.NewAVCConfig(base.frames[0].Metadata.(h264.AccessUnit), alt.frames[0].Metadata.(h264.AccessUnit))
	if err != nil {
		t.Fatal(err)
	}
	for _, opt := range []Options{{Mode: MSE}, {Mode: Fixed, Config: known}, {Mode: MSE, Config: known}, {Mode: InBand}} {
		out := collect(t, opt, frames, 3600)
		want := len(frames) + 1
		if opt.Mode == MSE && !opt.Config.Contains(alt.frames[0].Metadata.(h264.AccessUnit)) {
			want++
		}
		if len(out) != want {
			t.Fatalf("mode %d produced %d segments, want %d", opt.Mode, len(out), want)
		}
	}

	if os.Getenv("GO2RTC_MP4_FFPROBE") != "" {
		out := collect(t, Options{Mode: InBand}, alt.frames, 3600)
		verifyWithFFmpeg(t, "alt", out, alt, 0)
	}
}

func TestMSEStagesUndeclaredConfigurationUntilIDR(t *testing.T) {
	base, alt := loadFixture(t, "baseline"), loadFixture(t, "alt")
	baseIDR := base.frames[0].Metadata.(h264.AccessUnit)
	baseInter := base.frames[1].Metadata.(h264.AccessUnit)
	altInter := alt.frames[1].Metadata.(h264.AccessUnit)
	m, _ := NewMuxer(Options{Mode: MSE})
	var configs []h264.AVCConfig
	emit := func(s Segment) error {
		c, err := h264.ParseAVCConfig(box(t, s.Header, "avcC"))
		configs = append(configs, c)
		return err
	}
	// Exercise the output policy using individually configured pictures.
	// The codec handles parameter-set activation separately.
	for _, step := range []struct {
		au    h264.AccessUnit
		ready bool
		inits int
	}{
		{baseIDR, true, 1},
		{altInter, false, 1},
		{baseInter, false, 1},
		{baseIDR, true, 2},
		{altInter, true, 2},
		{baseIDR, true, 2},
	} {
		ready, err := m.configure(step.au, emit)
		if err != nil || ready != step.ready || len(configs) != step.inits {
			t.Fatalf("configuration policy got ready %v, %d inits, %v", ready, len(configs), err)
		}
	}
	if configs[0].Contains(altInter) || !configs[1].Contains(altInter) || !configs[1].Contains(baseIDR) {
		t.Fatal("the replacement configuration did not cover both active pairs")
	}
}

func TestSourceLossAndClockRestart(t *testing.T) {
	base, resize := loadFixture(t, "baseline"), loadFixture(t, "resize")
	source, err := h264.NewSource(nil, stream.Limits{MaxBytes: 1 << 20, MaxFrames: 40, MaxDuration: 90000})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := source.Subscribe(4)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	pay, _ := h264.RTPPay(132, 96, 101)
	m, _ := NewMuxer(Options{})
	var out []Segment
	emit := func(s Segment) error { out = append(out, s); return nil }
	push := func(data []byte, stamp uint32, drop bool) {
		t.Helper()
		au := h264.AccessUnit{AVCC: data, Timestamp: stamp, HasTimestamp: true}
		if err := pay.Push(au, func(pkt rtp.Packet) {
			if !drop {
				if err := source.Push(&pkt); err != nil {
					t.Fatal(err)
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		for len(sub.Frames()) != 0 {
			if err := m.Push(<-sub.Frames(), emit); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, data := range base.raw {
		push(data, base.frames[i].Timestamp, i == 4)
	}
	source.ResetClock()
	for i, data := range resize.raw {
		push(data, 199+uint32(resize.Packets[i].PTS), false)
	}
	if err := m.Flush(3600, emit); err != nil {
		t.Fatal(err)
	}
	var old, recovered, restarted bool
	for _, s := range out {
		if s.Init {
			continue
		}
		info := inspectFragment(t, s)
		switch {
		case s.Generation == 0:
			old = true
		case s.ClockGeneration == 0 && !recovered:
			if info.dts != uint64(base.Packets[9].PTS-base.Packets[0].PTS) || info.flags&(1<<16) != 0 {
				t.Fatal("decoding recovery shifted the sampling clock")
			}
			recovered = true
		case s.ClockGeneration != 0 && !restarted:
			if info.dts != 0 || info.flags&(1<<16) != 0 {
				t.Fatal("new clock did not start at an independent zero-based sample")
			}
			restarted = true
		}
	}
	if !old || !recovered || !restarted {
		t.Fatal("expected original, recovered, and restarted media")
	}
}

func TestSimultaneousCachedConsumers(t *testing.T) {
	f := loadFixture(t, "main")
	source, err := h264.NewSource(nil, stream.Limits{MaxBytes: 1 << 20, MaxFrames: 40, MaxDuration: 90000})
	if err != nil {
		t.Fatal(err)
	}
	in, _ := h264.RTPPay(132, 96, 101)
	out, _ := h264.RTPPay(104, 97, 102)
	m, _ := NewMuxer(Options{})
	var got, samples int
	depay := h264.RTPDepay(nil, func(a h264.AccessUnit) {
		if !bytes.Equal(a.AVCC, f.frames[got].Payload) || a.Timestamp != f.frames[got].Timestamp {
			t.Errorf("RTP consumer picture %d differs", got)
		}
		got++
	})
	emit := func(s Segment) error {
		if !s.Init {
			samples++
		}
		return nil
	}
	var mp4sub, rtpsub *stream.Consumer
	drain := func() {
		t.Helper()
		for len(mp4sub.Frames()) != 0 {
			x, y := <-mp4sub.Frames(), <-rtpsub.Frames()
			if &x.Payload[0] != &y.Payload[0] {
				t.Fatal("consumer payloads do not share the source AU")
			}
			if err := m.Push(x, emit); err != nil {
				t.Fatal(err)
			}
			if err := out.Push(y.Metadata.(h264.AccessUnit), func(pkt rtp.Packet) {
				if err := depay.Push(&pkt); err != nil {
					t.Fatal(err)
				}
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, data := range f.raw {
		au := h264.AccessUnit{AVCC: data, Timestamp: f.frames[i].Timestamp, HasTimestamp: true}
		if err := in.Push(au, func(pkt rtp.Packet) {
			if err := source.Push(&pkt); err != nil {
				t.Fatal(err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			mp4sub, err = source.Subscribe(2)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(mp4sub.Close)
			rtpsub, err = source.Subscribe(2)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(rtpsub.Close)
		}
		if i >= 3 {
			drain()
		}
	}
	if err := m.Flush(3600, emit); err != nil || samples != len(f.frames) || got != len(f.frames) {
		t.Fatalf("simultaneous consumers received %d MP4 and %d RTP samples: %v", samples, got, err)
	}
}

func TestFlushRequiresFinalDurationForVFR(t *testing.T) {
	f := loadFixture(t, "baseline")
	m, _ := NewMuxer(Options{})
	var segments int
	emit := func(s Segment) error { segments++; return nil }
	if err := m.Push(f.frames[0], emit); err != nil {
		t.Fatal(err)
	}
	if err := m.Flush(0, emit); !errors.Is(err, ErrDurationRequired) {
		t.Fatalf("expected explicit duration, got %v", err)
	}
	if err := m.Flush(1800, emit); err != nil || segments != 2 {
		t.Fatalf("final duration did not finish the pending sample: %v", err)
	}
}
