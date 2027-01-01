package format

import (
	"bytes"
	"encoding/hex"
	"errors"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

type OpenFunc func(core.PeekReader) (core.Producer, error)

type format struct {
	signature string
	open      OpenFunc
}

var (
	formatsMu sync.Mutex
	formats   []format
)

// Register associates a 1 to 4 byte stream prefix with a producer constructor.
// Normally called from a module Init function.
func Register(signature string, open OpenFunc) {
	formatsMu.Lock()
	formats = append(formats, format{signature, open})
	formatsMu.Unlock()
}

// Open selects a registered producer using buffered lookahead.
// The reader must support at least four bytes of lookahead.
func Open(rd core.PeekReader) (core.Producer, error) {
	// The API can start serving before all modules have been initialized.
	formatsMu.Lock()
	formats := formats
	formatsMu.Unlock()

	b, err := rd.Peek(4)
	if err != nil {
		return nil, err
	}

	for _, f := range formats {
		if bytes.HasPrefix(b, []byte(f.signature)) {
			return f.open(rd)
		}
	}

	return nil, errors.New("format: unsupported header: " + hex.EncodeToString(b))
}
