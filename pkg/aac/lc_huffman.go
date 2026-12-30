package aac

import (
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

// A negative edge identifies a leaf; zero is an absent edge. The tables are
// shared by all decoders and are constructed only when decoding is requested.
type lcHuffman [][2]int16

var lcHuffmanTables = sync.OnceValue(func() *[12]lcHuffman {
	tables := new([12]lcHuffman)
	for i, words := range lcCodebooks {
		tree := make(lcHuffman, 1, len(words)-1)
		for symbol, word := range words {
			node := 0
			for bit := int(word>>19) - 1; bit >= 0; bit-- {
				b := (word >> bit) & 1
				if bit == 0 {
					tree[node][b] = -int16(symbol + 1)
					break
				}
				if tree[node][b] == 0 {
					tree[node][b] = int16(len(tree))
					tree = append(tree, [2]int16{})
				}
				node = int(tree[node][b])
			}
		}
		tables[i] = tree
	}
	return tables
})

func (t lcHuffman) read(r *bits.Reader) (int, error) {
	node := int16(0)
	for i := 0; i < 19; i++ {
		node = t[node][r.ReadBit()]
		if r.EOF || node == 0 {
			return 0, errLCData
		}
		if node < 0 {
			return int(-node) - 1, nil
		}
	}
	return 0, errLCData
}

func lcSpectral(r *bits.Reader, book int, dst []int16) error {
	symbol, err := lcHuffmanTables()[book].read(r)
	if err != nil {
		return err
	}
	radix, shift, _ := lcBookParams(book)
	for i := len(dst) - 1; i >= 0; i-- {
		dst[i] = int16(symbol%radix - shift)
		symbol /= radix
	}
	if shift == 0 {
		for i, v := range dst {
			if v != 0 && r.ReadBit() != 0 {
				dst[i] = -v
			}
		}
	}
	if book == 11 {
		for i, v := range dst {
			if v != 16 && v != -16 {
				continue
			}
			n := 4
			for r.ReadBit() != 0 {
				n++
				if n > 12 {
					return errLCData
				}
			}
			a := int16(1<<n | r.ReadBits(byte(n)))
			if v < 0 {
				a = -a
			}
			dst[i] = a
		}
	}
	if r.EOF {
		return errLCData
	}
	return nil
}

// lcBookParams describes the signed or unsigned tuples shared by both directions.
func lcBookParams(book int) (radix, shift, dim int) {
	radix, dim = 3, 4
	switch book {
	case 1, 2:
		shift = 1
	case 5, 6:
		radix, shift, dim = 9, 4, 2
	case 7, 8:
		radix, dim = 8, 2
	case 9, 10:
		radix, dim = 13, 2
	case 11:
		radix, dim = 17, 2
	}
	return
}
