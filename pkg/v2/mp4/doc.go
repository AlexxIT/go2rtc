// Package mp4 writes single-video-track fragmented MP4 from the shared stream.
//
// Create one Muxer per consumer and pass frames from an h264.Source
// subscription to Push in decoding order. A subscriber can start at the
// cached IDR and continue live through the same muxer. Each Segment owns
// its box headers and shares immutable source payload bytes. WriteTo
// writes those bytes directly, including when avc1 must skip parameter sets
// between other NAL units. The muxer keeps a timing window and one pending
// sample. GOP replay remains the source's responsibility.
//
// # Timeline
//
// The track uses 90 kHz ticks. The shared clock unwraps presentation times
// across 32-bit wrap and preserves reordering. h264.DTS uses the DPB output
// delay from picture timing SEI (H.264 Annex C and D.2.3) when available.
// Otherwise it assigns the sorted observed presentation instants to
// pictures in decoding order, with up to 16 frames of lookahead as
// described in h264.DTS. This preserves relative PTS and VFR intervals
// and estimates a valid decode schedule. Recovering the original decode
// clock requires decoder timing or externally supplied DTS.
//
// The first DTS of a clock domain maps to zero. A duration is the
// difference between successive DTS values. Flush needs the final
// duration unless the SPS signals an exact fixed progressive period.
// Timing errors are reported. Pictures with field coding are unsupported.
//
// A change of Frame.Generation closes the old reorder window and waits
// for the next IDR. The last pending picture of the old generation is
// written only if its duration can be derived independently from the SPS.
// A decoding gap retains the clock origin. Frame.ClockGeneration marks an
// explicitly restarted producer clock. Each new clock domain maps to its
// own zero-based timeline, and a receiver positions it using the
// Segment.ClockGeneration (for example with MSE timestampOffset).
// Timestamp wrap, ordinary IDRs and parameter-set changes keep continuity.
//
// # Configuration policies
//
// ISO/IEC 14496-15:2024 §§5.3.2.1, 5.4.4 and 5.4.5 define avcC, the
// location of parameter sets for avc1/avc3, and AVC sync samples.
// This package uses configured H.264 IDRs as sync samples.
//
// MSE and Fixed put SPS/PPS in avcC and omit them from samples. Exact
// active versions already contained in avcC can be used without a new
// initialization segment. In MSE mode an unknown active version on a
// dependent picture suspends output until an IDR. Compatible sets learned
// during the suspension can be included in the replacement avcC. Other
// pictures keep their original presentation times. Fixed reports the
// incompatible configuration. Provide Options.Config when the initial
// record must cover multiple known IDs.
//
// InBand uses avc3 with an empty parameter-set list in avcC. Normalized
// sync samples carry the active pair and subsequent samples supply
// missing versions on first use within that GOP. Updates within the
// advertised decoder format can stay in-band. Resolution, profile, colour,
// chroma and bit-depth changes, and increases beyond the advertised level,
// require a new initialization segment at an IDR under this implementation's
// policy. Player support for avc3 and for decoder format changes varies.
//
// The [MSE ISO BMFF byte stream format] §§3–5 requires the fragmented
// initialization form and movie-fragment-relative media addressing. Each
// media segment here has one sample, a tfdt and a trun in moof, and its
// mdat. The track ID and timescale stay stable across replacement
// initialization segments. The caller manages browser codec changes and
// SourceBuffer offsets. See also [Media Source Extensions] §5.5.7.
//
// [MSE ISO BMFF byte stream format]: https://www.w3.org/TR/mse-byte-stream-format-isobmff/
// [Media Source Extensions]: https://www.w3.org/TR/media-source-2/#sourcebuffer-init-segment-received
package mp4
