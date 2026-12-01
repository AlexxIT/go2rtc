package h264

import (
	"bytes"
	"testing"
)

func configPicture(t testing.TB, n *Normalizer, c streamConfig) AccessUnit {
	t.Helper()
	au, err := n.Normalize(AccessUnit{AVCC: makeAVCC(
		c.sps(), c.pps(), c.slice(sliceFields{idr: true, sliceType: 2, ref: 3}),
	)})
	if err != nil {
		t.Fatal(err)
	}
	return au
}

func TestAVCConfigVersionsAndIDs(t *testing.T) {
	n := NewNormalizer(nil)
	a := configPicture(t, n, baseline)
	bConfig := baseline
	bConfig.spsID, bConfig.ppsID = 30, 255
	b := configPicture(t, n, bConfig)
	config, err := NewAVCConfig(b, a, b)
	if err != nil {
		t.Fatal(err)
	}
	record, err := config.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseAVCConfig(record)
	if err != nil || !parsed.Equal(config) || !parsed.Contains(a) || !parsed.Contains(b) {
		t.Fatalf("configuration lost IDs or versions: %v", err)
	}
	if f := parsed.Format(); f.Width != 256 || f.Height != 256 || f.Profile != 66 || f.Level != 30 {
		t.Fatalf("unexpected SPS format %+v", f)
	}
	var receiver Parser
	receiver.AddAVCConfig(parsed)
	idr := bConfig.slice(sliceFields{idr: true, sliceType: 2, ref: 3})
	received, err := NewNormalizer(&receiver).Normalize(AccessUnit{AVCC: makeAVCC(idr)})
	if err != nil || !parsed.Contains(received) {
		t.Fatalf("stored record could not configure a new parser: %v", err)
	}

	bConfig.bottomPOC = true
	replacement := configPicture(t, n, bConfig)
	if _, err := NewAVCConfig(b, replacement); err == nil {
		t.Fatal("accepted simultaneous versions of one PPS ID")
	}
	merged, err := config.With(replacement)
	if err != nil || !merged.Contains(replacement) || merged.Contains(b) ||
		!merged.Contains(a) || !config.Contains(b) {
		t.Fatalf("could not update PPS without mutating retained versions: %v", err)
	}
	clear(record)
	recordAgain, err := parsed.MarshalBinary()
	if err != nil || bytes.Equal(record, recordAgain) || !parsed.Contains(b) {
		t.Fatal("parsed avcC retained caller-owned bytes")
	}
}

func TestAVCConfigRejectsMalformedRecords(t *testing.T) {
	config, err := NewAVCConfig(configPicture(t, NewNormalizer(nil), baseline))
	if err != nil {
		t.Fatal(err)
	}
	valid, err := config.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	for i := range len(valid) {
		if _, err := ParseAVCConfig(valid[:i]); err == nil {
			t.Fatalf("accepted truncation at byte %d", i)
		}
	}
	for _, invalid := range []struct {
		position int
		value    byte
	}{
		{0, 0}, {2, 1}, {3, 10}, {4, 0x7f}, {4, 0xfd}, {5, 1}, {5, 0xff},
		{6, 0xff}, {8, 8}, {8, 0xe7},
	} {
		data := bytes.Clone(valid)
		data[invalid.position] = invalid.value
		if _, err := ParseAVCConfig(data); err == nil {
			t.Fatalf("accepted invalid field %+v", invalid)
		}
	}
}

func FuzzAVCConfig(f *testing.F) {
	config, err := NewAVCConfig(configPicture(f, NewNormalizer(nil), baseline))
	if err != nil {
		f.Fatal(err)
	}
	record, err := config.MarshalBinary()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(record)
	f.Add([]byte{1, 100, 0, 31, 255, 224, 0, 253, 248, 248, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := ParseAVCConfig(data)
		if err != nil {
			return
		}
		encoded, err := c.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := ParseAVCConfig(encoded)
		if err != nil || !parsed.Equal(c) {
			t.Fatalf("configuration round trip: %v", err)
		}
	})
}
