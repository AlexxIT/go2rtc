package reolink

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
)

// encodeOwnedToAVCC reuses access units with nonempty NALs, four-byte start codes, and no AUD.
// Preview owns packet data; other layouts use the local allocating converter.
func encodeOwnedToAVCC(codec string, data []byte) []byte {
	inPlace, single := ownedAVCCLayout(codec, data)
	if !inPlace {
		return encodeAnnexBToAVCC(codec, data)
	}
	if single {
		binary.BigEndian.PutUint32(data, uint32(len(data)-4))
		return data
	}
	header, nalu := 0, 4
	for {
		offset := bytes.Index(data[nalu:], []byte{0, 0, 1})
		if offset < 0 {
			binary.BigEndian.PutUint32(data[header:], uint32(len(data)-nalu))
			return data
		}
		next := nalu + offset - 1
		binary.BigEndian.PutUint32(data[header:], uint32(next-nalu))
		header, nalu = next, next+4
	}
}

func ownedAVCCLayout(codec string, data []byte) (inPlace, single bool) {
	if codec != "H264" && codec != "H265" {
		return false, false
	}
	if len(data) < 5 || binary.BigEndian.Uint32(data) != 1 {
		return false, false
	}
	for nalu := 4; ; {
		if nalu >= len(data) || isVideoAUD(codec, data[nalu]) {
			return false, false
		}
		offset := bytes.Index(data[nalu:], []byte{0, 0, 1})
		if offset < 0 {
			return true, nalu == 4
		}
		marker := nalu + offset
		if marker <= nalu+1 || data[marker-1] != 0 {
			return false, false
		}
		nalu = marker + 3
	}
}

func encodeAnnexBToAVCC(codec string, data []byte) []byte {
	if codec != "H264" && codec != "H265" {
		return nil
	}
	for i, value := range data {
		if value != 0 {
			if value != 1 || i < 2 {
				return nil
			}
			break
		}
	}
	out := make([]byte, 0, len(data)+4)
	var start int
	for i := 0; ; i++ {
		var offset int
		if i+3 < len(data) {
			if data[i] == 0 && data[i+1] == 0 {
				if data[i+2] == 1 {
					offset = 3
				} else if data[i+2] == 0 && data[i+3] == 1 {
					offset = 4
				} else {
					continue
				}
			} else {
				continue
			}
		} else {
			i = len(data)
		}
		if start != 0 {
			out = binary.BigEndian.AppendUint32(out, uint32(i-start))
			out = append(out, data[start:i]...)
		}
		if i += offset; i == len(data) {
			break
		}
		if isVideoAUD(codec, data[i]) {
			start = 0
		} else {
			start = i
		}
	}
	return out
}

func isVideoAUD(codec string, header byte) bool {
	switch codec {
	case "H264":
		return header&0x1f == 9
	case "H265":
		return (header>>1)&0x3f == 35
	default:
		return false
	}
}

func validVideoConfig(codec string, data []byte) bool {
	info, err := inspectVideoPayload(codec, data)
	return err == nil && info.keyframe && info.fullParameters
}

type videoPayload struct {
	picture        bool
	keyframe       bool
	hasParameters  bool
	fullParameters bool
}

func inspectVideoPayload(codec string, data []byte) (videoPayload, error) {
	minNALU := 1
	if codec == "H265" {
		minNALU = 2
	} else if codec != "H264" {
		return videoPayload{}, fmt.Errorf("unsupported codec %q", codec)
	}
	if len(data) < 4+minNALU {
		return videoPayload{}, fmt.Errorf("invalid AVCC framing")
	}
	var first, second, third, picture, keyframe bool
	var pictures int
	index := 0
	for len(data) != 0 {
		if len(data) < 4 {
			return videoPayload{}, fmt.Errorf("invalid AVCC framing")
		}
		size := binary.BigEndian.Uint32(data)
		if size < uint32(minNALU) || uint64(size) > uint64(len(data)-4) {
			return videoPayload{}, fmt.Errorf("invalid AVCC framing")
		}
		nalu := data[4 : 4+int(size)]
		switch codec {
		case "H264":
			typeID := nalu[0] & 0x1f
			if nalu[0]&0x80 != 0 {
				return videoPayload{}, fmt.Errorf("NAL %d has forbidden bit", index)
			}
			if typeID == 0 || typeID >= 24 {
				return videoPayload{}, fmt.Errorf("NAL %d has type %d", index, typeID)
			}
			if len(nalu) == 1 && (typeID <= h264.NALUTypeIFrame || typeID == h264.NALUTypePPS) {
				return videoPayload{}, fmt.Errorf("NAL %d has no H264 payload", index)
			}
			if typeID <= h264.NALUTypeIFrame {
				// Stray Baichuan headers near a slice end can pass framing checks.
				// Interior 00 00 00 is forbidden. Allow Annex B trailing zeros.
				tail := nalu[max(1, len(nalu)-256):]
				if bytes.Contains(bytes.TrimRight(tail, "\x00"), []byte{0, 0, 0}) {
					return videoPayload{}, fmt.Errorf("NAL %d has unescaped H264 slice data", index)
				}
				picture = true
			}
			switch typeID {
			case h264.NALUTypeSPS:
				if len(nalu) < 4 {
					return videoPayload{}, fmt.Errorf("NAL %d has truncated H264 SPS", index)
				}
				first = true
			case h264.NALUTypePPS:
				second = true
			case h264.NALUTypeIFrame:
				keyframe = true
			}
		case "H265":
			typeID := (nalu[0] >> 1) & 0x3f
			if nalu[0]&0x80 != 0 {
				return videoPayload{}, fmt.Errorf("NAL %d has forbidden bit", index)
			}
			if typeID >= 48 {
				return videoPayload{}, fmt.Errorf("NAL %d has type %d", index, typeID)
			}
			if nalu[1]&7 == 0 {
				return videoPayload{}, fmt.Errorf("NAL %d has temporal ID zero", index)
			}
			if typeID <= 31 {
				if len(nalu) < 3 {
					return videoPayload{}, fmt.Errorf("NAL %d has truncated slice header", index)
				}
				// Count picture starts only in the base layer, not additional slices or layers.
				if nalu[0]&1 == 0 && nalu[1]&0xf8 == 0 && nalu[2]&0x80 != 0 {
					pictures++
					picture = true
					switch typeID {
					case h265.NALUTypeIFrame, h265.NALUTypeIFrame2, h265.NALUTypeIFrame3:
						keyframe = true
					}
				}
			} else if typeID <= h265.NALUTypePPS && len(trimParameterPadding(nalu, 2)) == 2 {
				return videoPayload{}, fmt.Errorf("NAL %d has no H265 parameter payload", index)
			}
			switch typeID {
			case h265.NALUTypeVPS:
				first = true
			case h265.NALUTypeSPS:
				second = true
			case h265.NALUTypePPS:
				third = true
			}
		}
		data = data[4+int(size):]
		index++
	}
	if keyframe && pictures > 1 {
		return videoPayload{}, fmt.Errorf("H265 keyframe contains multiple base-layer pictures")
	}
	return videoPayload{
		picture: picture, keyframe: keyframe, hasParameters: first || second || third,
		fullParameters: first && second && (codec == "H264" || third),
	}, nil
}

const maxH264Sets = 64
const parameterDigestSize = sha256.Size + 1

func trimParameterPadding(nalu []byte, minSize int) []byte {
	// Parameter-set RBSPs end with a nonzero trailing-bits byte.
	for len(nalu) > minSize && nalu[len(nalu)-1] == 0 {
		nalu = nalu[:len(nalu)-1]
	}
	return nalu
}

func videoParameterDigest(typeID byte, nalu []byte, minSize int) (key [parameterDigestSize]byte) {
	digest := sha256.Sum256(trimParameterPadding(nalu, minSize))
	key[0] = typeID
	copy(key[1:], digest[:])
	return
}

// Inter frames may repeat a subset of the sorted, advertised parameter sets.
func videoParametersKnown(codec string, data []byte, known string) bool {
	count := 0
	for len(data) != 0 {
		size := int(binary.BigEndian.Uint32(data))
		nalu := data[4 : 4+size]
		data = data[4+size:]
		typeID, header := nalu[0]&0x1f, 1
		if codec == "H265" {
			typeID, header = (nalu[0]>>1)&0x3f, 2
			if typeID < h265.NALUTypeVPS || typeID > h265.NALUTypePPS {
				continue
			}
		} else {
			if typeID != h264.NALUTypeSPS && typeID != h264.NALUTypePPS {
				continue
			}
			count++
			if count > maxH264Sets {
				return false
			}
		}
		key := videoParameterDigest(typeID, nalu, header)
		if _, ok := sort.Find(len(known)/len(key), func(i int) int {
			offset := i * len(key)
			for j, value := range key {
				if value != known[offset+j] {
					return int(value) - int(known[offset+j])
				}
			}
			return 0
		}); !ok {
			return false
		}
	}
	return true
}

// videoParameterSignature reuses known when the validated canonical sets match.
func videoParameterSignature(codec string, data []byte, known string) (string, error) {
	// Bound distinct encoded sets, not harmless repetitions.
	const maxH265Sets = 64 * (16 + 16 + 64)
	minSize := uint32(1)
	var required uint64
	switch codec {
	case "H264":
		required = uint64(1)<<h264.NALUTypeSPS | uint64(1)<<h264.NALUTypePPS
	case "H265":
		minSize = 2
		required = uint64(1)<<h265.NALUTypeVPS | uint64(1)<<h265.NALUTypeSPS | uint64(1)<<h265.NALUTypePPS
	default:
		return "", mediaErrorf("reolink: unsupported video codec %q", codec)
	}
	var common [3][parameterDigestSize]byte
	sets := common[:0]
	var found uint64
	h264Count := 0
	h265Sets := make(map[[parameterDigestSize]byte]struct{})
	for len(data) >= 4 {
		size := binary.BigEndian.Uint32(data)
		if size < minSize || uint64(size) > uint64(len(data)-4) {
			return "", mediaErrorf("reolink: invalid %s parameter sets", codec)
		}
		nalu := data[4 : 4+int(size)]
		typeID := nalu[0] & 0x1f
		if codec == "H265" {
			typeID = (nalu[0] >> 1) & 0x3f
		}
		setMask := uint64(1) << typeID
		if required&setMask != 0 {
			if codec == "H264" {
				if h264Count == maxH264Sets {
					return "", mediaErrorf("reolink: H264 parameter sets exceed %d", maxH264Sets)
				}
				h264Count++
			}
			found |= setMask
			raw := videoParameterDigest(typeID, nalu, int(minSize))
			if codec == "H265" {
				if _, ok := h265Sets[raw]; !ok {
					if len(h265Sets) == maxH265Sets {
						return "", mediaErrorf("reolink: H265 parameter sets exceed %d", maxH265Sets)
					}
					h265Sets[raw] = struct{}{}
					sets = append(sets, raw)
				}
			} else if !slices.Contains(sets, raw) {
				sets = append(sets, raw)
			}
		}
		data = data[4+int(size):]
	}
	if len(data) != 0 || found != required {
		return "", mediaErrorf("reolink: invalid %s parameter sets", codec)
	}
	slices.SortFunc(sets, func(a, b [parameterDigestSize]byte) int {
		return bytes.Compare(a[:], b[:])
	})
	if len(known) == len(sets)*parameterDigestSize {
		i := 0
		for ; i < len(sets); i++ {
			if known[i*parameterDigestSize:(i+1)*parameterDigestSize] != string(sets[i][:]) {
				break
			}
		}
		if i == len(sets) {
			return known, nil
		}
	}
	var signature strings.Builder
	signature.Grow(len(sets) * parameterDigestSize)
	for _, set := range sets {
		signature.Write(set[:])
	}
	return signature.String(), nil
}
