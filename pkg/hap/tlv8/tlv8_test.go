package tlv8

import (
	bytespkg "bytes"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

func TestMarshal(t *testing.T) {
	type Struct struct {
		Byte    byte    `tlv8:"1"`
		Uint16  uint16  `tlv8:"2"`
		Uint32  uint32  `tlv8:"3"`
		Float32 float32 `tlv8:"4"`
		String  string  `tlv8:"5"`
		Slice   []byte  `tlv8:"6"`
		Array   [4]byte `tlv8:"7"`
	}

	src := Struct{
		Byte:    1,
		Uint16:  2,
		Uint32:  3,
		Float32: 1.23,
		String:  "123",
		Slice:   []byte{1, 2, 3},
		Array:   [4]byte{1, 2, 3, 4},
	}

	b, err := Marshal(src)
	if err != nil {
		t.Fatal(err)
	}

	var dst Struct
	err = Unmarshal(b, &dst)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := src, dst; !reflect.DeepEqual(got, want) {
		t.Fatalf("dst = %v, want %v", got, want)
	}
}

func TestBytes(t *testing.T) {
	bytes := make([]byte, 255)
	for i := 0; i < len(bytes); i++ {
		bytes[i] = byte(i)
	}

	type Struct struct {
		String string `tlv8:"1"`
	}
	src := Struct{
		String: string(bytes),
	}

	b, err := Marshal(src)
	if err != nil {
		t.Fatal(err)
	}

	var dst Struct
	err = Unmarshal(b, &dst)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := src, dst; got != want {
		t.Fatalf("dst = %v, want %v", got, want)
	}
	if want, got := bytes, []byte(dst.String); !((got == nil) == (want == nil) && bytespkg.Equal(got, want)) {
		t.Fatalf("[]byte(dst.String) = %x, want %x", got, want)
	}
}

func TestVideoCodecParams(t *testing.T) {
	type VideoCodecParams struct {
		ProfileID         []byte `tlv8:"1"`
		Level             []byte `tlv8:"2"`
		PacketizationMode byte   `tlv8:"3"`
		CVOEnabled        []byte `tlv8:"4"`
		CVOID             []byte `tlv8:"5"`
	}

	src, err := hex.DecodeString("0101010201000000020102030100040100")
	if err != nil {
		t.Fatal(err)
	}

	var v VideoCodecParams
	err = Unmarshal(src, &v)
	if err != nil {
		t.Fatal(err)
	}

	dst, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	// Unmarshal accepts 0x00 separator, Marshal writes 0x00
	if got := hex.EncodeToString(dst); got != "0101010201000000020102030100040100" {
		t.Fatalf("hex.EncodeToString(dst) = %q, want %q", got, "0101010201000000020102030100040100")
	}
}

func TestInterface(t *testing.T) {
	type Struct struct {
		Byte byte `tlv8:"1"`
	}

	src := Struct{
		Byte: 1,
	}
	var v1 any = &src

	b, err := Marshal(v1)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := []byte{1, 1, 1}, b; !bytespkg.Equal(got, want) {
		t.Fatalf("b = %x, want %x", got, want)
	}

	var dst Struct
	var v2 any = &dst

	err = Unmarshal(b, v2)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := src, dst; got != want {
		t.Fatalf("dst = %v, want %v", got, want)
	}
}

func TestSlice1(t *testing.T) {
	var v struct {
		VideoAttrs []struct {
			Width     uint16 `tlv8:"1"`
			Height    uint16 `tlv8:"2"`
			Framerate uint8  `tlv8:"3"`
		} `tlv8:"3"`
	}

	s := `030b010280070202380403011e 0000 030b010200050202d00203011e`
	b1, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}

	err = Unmarshal(b1, &v)
	if err != nil {
		t.Fatal(err)
	}

	if got := len(v.VideoAttrs); got != 2 {
		t.Fatalf("len(v.VideoAttrs) = %v, want %v", got, 2)
	}

	b2, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := b1, b2; !((got == nil) == (want == nil) && bytespkg.Equal(got, want)) {
		t.Fatalf("b2 = %x, want %x", got, want)
	}
}

func TestSlice2(t *testing.T) {
	var v []struct {
		Width     uint16 `tlv8:"1"`
		Height    uint16 `tlv8:"2"`
		Framerate uint8  `tlv8:"3"`
	}

	s := `010280070202380403011e 0000 010200050202d00203011e`
	b1, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}

	err = Unmarshal(b1, &v)
	if err != nil {
		t.Fatal(err)
	}

	if got := len(v); got != 2 {
		t.Fatalf("len(v) = %v, want %v", got, 2)
	}

	b2, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := b1, b2; !((got == nil) == (want == nil) && bytespkg.Equal(got, want)) {
		t.Fatalf("b2 = %x, want %x", got, want)
	}
}

func FuzzUnmarshal(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{1, 1, 42, 2, 2, 1, 0, 5, 3, 'a', 'b', 'c'})
	f.Add([]byte{2, 255, 1, 2})
	f.Add([]byte{255, 0, 1, 1, 7})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4<<10 {
			return
		}
		var dst struct {
			Byte   uint8   `tlv8:"1"`
			Short  uint16  `tlv8:"2"`
			Word   uint32  `tlv8:"3"`
			Long   uint64  `tlv8:"4"`
			Text   string  `tlv8:"5"`
			Values []uint8 `tlv8:"6"`
			Nested struct {
				Value uint16 `tlv8:"1"`
			} `tlv8:"7"`
		}
		_ = Unmarshal(data, &dst)
	})
}

func TestBigStruct(t *testing.T) {
	// A nested struct whose body runs past 255 bytes must be split across
	// fragments sharing the same tag. Writing the length as a single byte
	// truncated it modulo 256 and silently corrupted the payload.
	type inner struct {
		Data string `tlv8:"1"`
	}
	type outer struct {
		Inner inner `tlv8:"9"`
	}

	v := outer{Inner: inner{Data: strings.Repeat("A", 300)}}

	b, err := Marshal(v)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	// inner body is 300 bytes of string split as 255+45, plus two 2-byte
	// headers = 304; the outer struct then splits that as 255+49.
	if want, got := byte(9), b[0]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := byte(255), b[1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := byte(9), b[257]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := byte(49), b[258]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	var out outer
	if err := Unmarshal(b, &out); err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if want, got := v.Inner.Data, out.Inner.Data; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestBigArray(t *testing.T) {
	// Same truncation applied to fixed-size byte arrays.
	type payload struct {
		Key [300]byte `tlv8:"1"`
	}

	var v payload
	for i := range v.Key {
		v.Key[i] = byte(i)
	}

	b, err := Marshal(v)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := byte(1), b[0]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := byte(255), b[1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := byte(1), b[257]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := byte(45), b[258]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	var out payload
	if err := Unmarshal(b, &out); err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if want, got := v.Key, out.Key; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}
