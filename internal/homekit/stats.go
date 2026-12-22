package homekit

import (
	"fmt"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/homekit"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
)

// describeConfig summarises what the Apple device asked for (no keys in it).
func describeConfig(conf *camera.SelectedStreamConfiguration) string {
	s := ""
	v := conf.VideoCodec
	if len(v.VideoAttrs) > 0 {
		a := v.VideoAttrs[0]
		s += fmt.Sprintf("video=%dx%d@%d", a.Width, a.Height, a.Framerate)
	}
	if len(v.RTPParams) > 0 {
		s += fmt.Sprintf(" max=%dkbps rtcp=%.1fs", v.RTPParams[0].MaxBitrate, v.RTPParams[0].RTCPInterval)
		if len(v.RTPParams[0].MaxMTU) > 0 {
			s += fmt.Sprintf(" mtu=%d", v.RTPParams[0].MaxMTU[0])
		}
	}
	a := conf.AudioCodec
	s += fmt.Sprintf(" audio_codec=%d", a.CodecType)
	if len(a.CodecParams) > 0 {
		p := a.CodecParams[0]
		s += fmt.Sprintf(" audio_ch=%d audio_rate=%v audio_ptime=%v", p.Channels, p.SampleRate, p.RTPTime)
	}
	if len(a.RTPParams) > 0 {
		s += fmt.Sprintf(" audio_max=%dkbps audio_pt=%d audio_rtcp=%.1fs", a.RTPParams[0].MaxBitrate, a.RTPParams[0].PayloadType, a.RTPParams[0].RTCPInterval)
	}
	return s
}

func describeFirst(st srtp.Stats, start time.Time) string {
	if st.FirstSend.IsZero() {
		return "first_video=none"
	}
	return fmt.Sprintf("first_video=%.2fs", st.FirstSend.Sub(start).Seconds())
}

func describeStats(st srtp.Stats, elapsed time.Duration) string {
	kbps := 0.0
	if sec := elapsed.Seconds(); sec > 0 {
		kbps = float64(st.SentBytes) * 8 / sec / 1000
	}
	return fmt.Sprintf("sent=%d pkts %.0fkbps pauses>0.3s=%d maxgap=%.2fs reports=%d lost=%d loss_reports=%d worst=%.0f%% jitter_max=%dms pli=%d fir=%d nack=%d tmmbr=%d",
		st.SentPackets, kbps, st.Pauses, st.MaxGap.Seconds(),
		st.Reports, st.Lost(), st.ReportsWithLoss, float64(st.FractionMax)*100/256,
		st.JitterMax/90, // video clock 90 kHz
		st.PLI, st.FIR, st.NACK, st.TMMBR)
}

// watchConsumer logs progress every 10 s while the session runs, and a summary at the end.
func (s *server) watchConsumer(consumer *homekit.Consumer, start time.Time, done <-chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			video, _ := consumer.Stats()
			log.Debug().Str("stream", s.stream).Msgf("[homekit] live remote=%s t=%.0fs %s",
				consumer.RemoteAddr, time.Since(start).Seconds(), describeStats(video, time.Since(start)))
		case <-done:
			elapsed := time.Since(start)
			video, audio := consumer.Stats()
			log.Info().Str("stream", s.stream).Msgf("[homekit] end remote=%s duration=%.0fs %s video: %s | audio: sent=%d pkts rtcp=%d reports=%d other_blocks=%d lost=%d",
				consumer.RemoteAddr, elapsed.Seconds(), describeFirst(video, start), describeStats(video, elapsed),
				audio.SentPackets, audio.RTCPPackets, audio.Reports, audio.OtherBlocks, audio.Lost())
			return
		}
	}
}
