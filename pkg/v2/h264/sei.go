package h264

import "github.com/AlexxIT/go2rtc/pkg/v2/h26x"

// RecoveryPointInfo contains the recovery point fields a consumer can use
// to decide when to resume display and whether exact recovery is signaled.
type RecoveryPointInfo struct {
	RecoveryFrameCount uint32
	ExactMatch         bool
	BrokenLink         bool
}

type recoveryPoint struct {
	info    RecoveryPointInfo
	present bool
}

// Prefer the shortest delay. For equal delays, keep the first valid message
// so its flags always come from that same message.
func (p *recoveryPoint) consider(info RecoveryPointInfo) {
	if !p.present || info.RecoveryFrameCount < p.info.RecoveryFrameCount {
		p.info, p.present = info, true
	}
}

func (p *recoveryPoint) readSEI(nal []byte) {
	var candidate recoveryPoint
	sei := h26x.NewSEI(nal[1:])

	for typ, r, ok := sei.Next(); ok; typ, r, ok = sei.Next() {
		if typ != 6 { // recovery_point
			continue
		}

		// H.264 D.1.8 defines these fields. D.2.8 requires
		// changing_slice_group_idc to be zero for streams without FMO.
		info := RecoveryPointInfo{
			RecoveryFrameCount: r.UE(),
			ExactMatch:         r.Bits(1) != 0,
			BrokenLink:         r.Bits(1) != 0,
		}
		if r.Bits(2) == 0 && info.RecoveryFrameCount <= 65535 && r.TrailingBits() == nil {
			candidate.consider(info)
		}
	}

	// Malformed framing makes message boundaries unreliable for this NAL.
	if sei.Err() == nil && candidate.present {
		p.consider(candidate.info)
	}
}
