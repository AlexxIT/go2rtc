// Package h264 frames and normalizes conventional single-layer H.264 streams.
// It supports NAL types 1 and 5 through 12 and rejects PPS slice groups (FMO).
// Call the RTP and bitstream components serially, letting emission callbacks
// return before calling them again. A cached Source supports concurrent
// subscription and keyframe requests.
//
// # Access units and parameter sets
//
// Supply NAL units and normalize access units in decoding order.
// [ITU-T H.264 (08/2024)] §7.4.1.2.3 defines access-unit ordering, including
// where AUD, SPS, PPS, and SEI appear relative to the primary picture. Section
// 7.4.1.2.4 specifies the slice-header comparisons used to find a new picture.
// The assembler uses first_mb_in_slice only to acquire synchronization on
// camera streams that send the slice containing macroblock zero first.
//
// Section 7.4.1.2.1 describes parameter-set activation. The parser resolves a
// primary slice's PPS and its referenced SPS and retains their versions with
// the picture. The normalizer tracks the delivered version of each ID since
// the last configured IDR. It sends a missing version before first use and
// repeats the active pair at immediate recovery points. This delivery policy
// follows the decoder refresh guidance in [RFC 6184] §8.5.1 and makes a GOP
// usable by receivers with no configuration from the preceding GOP.
//
// Completed access units own their AVCC storage. The assembler stops writing
// the buffer before emission, and unchanged normalization reuses it. Access
// units, parameter-set snapshots, and frames shared with subscribers are
// read-only. Consumers may keep these values for as long as they need them.
//
// Annex D.1.8 and D.2.8 specify the syntax and semantics of Recovery Point
// SEI. The signaled recovery count describes recovery in output order.
// Decoders can use the accompanying flags when deciding how to resume display.
// NAL reference priority (H.264 §7.4.1 and RFC 6184 §5.3) describes the
// picture. Discardability describes the whole AU, including its parameter
// sets, SEI, and other decoder state. Only complete configured non-reference
// frames free of such state are eligible. This package classifies AUs and
// leaves delivery unchanged.
// AVCConfig builds ISO/IEC 14496-15 decoder records from these snapshots.
// SPS parsing also retains VUI timing and HRD field widths for DTS. Picture
// order count determines output order in H.264 §8.2.1. It is not a timebase.
//
// # RTP
//
// The depayloader supports single NAL units, STAP-A, and FU-A as specified in
// [RFC 6184] §§5.6, 5.7.1, and 5.8. It expects packet sequence order for one SSRC
// and emits NAL units in decoding order (§§6.2–6.3). The assembler can use
// the marker as the early end-of-AU indication described in §5.1. It also
// uses timestamps and bitstream boundaries, and can ignore markers from
// senders that set them on individual slices.
//
// RTPPay packetizes a complete access unit in non-interleaved mode
// (RFC 6184 §6.3). Each consumer owns its sequence and SSRC state
// ([RFC 3550] §5.1). RTPPay copies the AU sampling timestamp and sets the
// marker only on the last packet. STAP-A and FU-A payload buffers belong
// to their packetizer and may be reused immediately after the callback.
//
// # Cached sources
//
// NewSource runs the input stages once. It caches from configured IDRs
// and makes the same AVCC and H.264 metadata available to all consumers.
// Cache limits affect replay independently of live delivery. Picture loss,
// including discard during input synchronization or due to missing parameter
// sets, invalidates the cache and pauses consumers until another configured
// IDR. The shared stream lock serializes subscription and live fan-out.
// Replay reserves its own queue space. A consumer that exhausts its live
// frame or payload-byte budget is detached and can reattach for a fresh GOP.
// A waiting subscriber can trigger a keyframe request after attachment,
// invalidation, or cache overflow. Requests coalesce and run outside the
// stream lock. A producer may use protocol-specific feedback, such as PLI
// ([RFC 4585] §6.3.1) or FIR ([RFC 5104] §4.3.1). Delivery resumes on an
// observed configured IDR. Cached and live frames carry the same decoding
// generation. Source.ResetClock additionally starts a new timestamp domain.
//
// [ITU-T H.264 (08/2024)]: https://www.itu.int/rec/T-REC-H.264-202408-S/en
// [RFC 6184]: https://www.rfc-editor.org/rfc/rfc6184.html
// [RFC 3550]: https://www.rfc-editor.org/rfc/rfc3550.html
// [RFC 4585]: https://www.rfc-editor.org/rfc/rfc4585.html#section-6.3.1
// [RFC 5104]: https://www.rfc-editor.org/rfc/rfc5104.html#section-4.3.1
package h264
