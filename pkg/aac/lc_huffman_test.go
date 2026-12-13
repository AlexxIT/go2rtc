package aac

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

func TestLCHuffmanTables(t *testing.T) {
	// FNV over the normative words extracted from JAAD revision 157.
	want := []uint32{0x2ec955ed, 0xd2e5c40b, 0x3d46d21b, 0x10634e6d, 0x3fd5ad34, 0x7f3ee8dd, 0x13924804, 0x952e1187, 0x20bb2bab, 0xe27e3b41, 0x2f5e954b, 0xc637df69}
	tables := lcHuffmanTables()
	for book, words := range lcCodebooks {
		hash := uint32(2166136261)
		kraft := 0
		for sym, v := range words {
			hash = (hash ^ v) * 16777619
			kraft += 1 << (19 - (v >> 19))
			var w lcTestWriter
			w.huff(book, sym)
			got, err := tables[book].read(bits.NewReader(w.Bytes()))
			if err != nil || got != sym {
				t.Fatalf("book %d symbol %d: %d %v", book, sym, got, err)
			}
		}
		if hash != want[book] || kraft != 1<<19 {
			t.Fatalf("book %d: hash %x, Kraft %d", book, hash, kraft)
		}
	}
}
