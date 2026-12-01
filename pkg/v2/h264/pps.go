package h264

import "github.com/AlexxIT/go2rtc/pkg/v2/h26x"

type pps struct {
	nal             []byte
	id              uint8
	spsID           uint8
	bottomPOC       bool
	redundantPicCnt bool
}

// An unsupported replacement must not leave an older PPS active for its ID.
var fmoPPS pps

func parsePPS(r *h26x.RBSP) (pps, error) {
	r.Bits(1) // entropy_coding_mode_flag
	set := pps{bottomPOC: r.Bits(1) != 0}
	groups := r.UE()
	if r.Err() != nil || groups > 7 {
		return pps{}, errPPS
	}
	if groups != 0 {
		return pps{}, errFMO
	}
	if r.UE() > 31 || r.UE() > 31 { // num_ref_idx_lX_default_active_minus1
		return pps{}, errPPS
	}
	r.Bits(1) // weighted_pred_flag
	if r.Bits(2) > 2 {
		return pps{}, errPPS
	}
	r.SE()    // pic_init_qp_minus26
	r.SE()    // pic_init_qs_minus26
	r.SE()    // chroma_qp_index_offset
	r.Bits(1) // deblocking_filter_control_present_flag
	r.Bits(1) // constrained_intra_pred_flag
	set.redundantPicCnt = r.Bits(1) != 0
	// The optional transform and scaling extension does not affect framing.
	if r.Err() != nil || (!r.MoreData() && r.TrailingBits() != nil) {
		return pps{}, errPPS
	}
	return set, nil
}
