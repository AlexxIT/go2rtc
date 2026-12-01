package h264

import "errors"

const (
	nalSlice   = 1
	nalIDR     = 5
	nalSEI     = 6
	nalSPS     = 7
	nalPPS     = 8
	nalAUD     = 9
	nalEndSeq  = 10
	nalEnd     = 11
	nalFiller  = 12
	maxNALSize = 8 << 20
)

var (
	errNAL         = errors.New("h264: invalid NAL unit")
	errUnsupported = errors.New("h264: unsupported NAL unit type")
)

func nalType(nal []byte) (byte, error) {
	if len(nal) == 0 || len(nal) > maxNALSize || nal[0]&0x80 != 0 {
		return 0, errNAL
	}
	typ := nal[0] & 31
	switch typ {
	case nalSlice, nalIDR, nalSEI, nalSPS, nalPPS, nalAUD, nalEndSeq, nalEnd, nalFiller:
		return typ, nil
	default:
		return 0, errUnsupported
	}
}
