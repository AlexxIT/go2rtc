package opus

// pcmPLC extrapolates the last decoded PCM when a packet is lost. Keep up
// to 30 ms of real audio, including enough history for a voice pitch search.
// This is output concealment, not a reconstruction of SILK/CELT state.
type pcmPLC struct {
	history [1440 * 2]int16
	valid   int // history length in sample frames
	period  int // repetition period in sample frames
	lost    int // concealed frames, saturated at fade
	fade    int
	voiced  bool
}

func (p *pcmPLC) remember(src []int16, rate, channels int) {
	history := p.history[:rate*30/1000*channels]
	n := min(len(src), len(history))
	copy(history, history[n:])
	copy(history[len(history)-n:], src[len(src)-n:])
	p.valid = min(len(history)/channels, p.valid+n/channels)
}

// Search for a common pitch across channels. The correlation also penalizes
// amplitude changes; keep the shorter period when two candidates are close.
func plcPitch(src []int16, rate, channels int) int {
	frames := len(src) / channels
	window := rate / 200 // compare the last 5 ms
	lo, hi := rate/600, min(rate/50, frames-window)
	if hi < lo {
		return 0
	}

	stride := max(1, rate/8000)
	start := frames - window
	var energy float64
	for i := start; i < frames; i += stride {
		for _, v := range src[i*channels : (i+1)*channels] {
			energy += float64(v) * float64(v)
		}
	}
	if energy == 0 {
		return 0
	}

	var best, correlation float64
	var period int
	search := func(lag int) {
		var cross, delayed float64
		for i := start; i < frames; i += stride {
			for c := 0; c < channels; c++ {
				x, y := float64(src[i*channels+c]), float64(src[(i-lag)*channels+c])
				cross += x * y
				delayed += y * y
			}
		}
		r := 2 * cross / (energy + delayed)
		score := r * (1 - 5*float64(lag)/float64(rate))
		if score > best {
			best, correlation, period = score, r, lag
		}
	}
	for lag := lo; lag <= hi; lag += stride {
		search(lag)
	}
	if period == 0 {
		return 0
	}
	for lag, end := max(lo, period-stride+1), min(hi, period+stride-1); lag <= end; lag++ {
		search(lag)
	}
	if correlation < .8 {
		return 0
	}
	return period
}

func (p *pcmPLC) pitch(rate, channels int) int {
	end := rate * 30 / 1000 * channels
	return plcPitch(p.history[end-p.valid*channels:end], rate, channels)
}

func (p *pcmPLC) conceal(dst []int16, rate, channels int) {
	history := p.history[:rate*30/1000*channels]
	if p.lost == 0 {
		p.period = p.pitch(rate, channels)
		p.voiced = p.period != 0
		if p.voiced {
			p.fade = rate * 60 / 1000
		} else {
			// With no reliable pitch, mirror a short tail to avoid hard
			// loop boundaries. Fade noise faster than periodic speech.
			p.period = min(p.valid, rate/200)
			p.fade = rate / 50
		}
	}

	tail := history[len(history)-p.period*channels:]
	for i := 0; i < len(dst)/channels; i++ {
		if p.lost >= p.fade || p.period == 0 {
			clear(dst[i*channels:])
			p.lost += min(p.fade-p.lost, len(dst)/channels-i)
			return
		}

		pos := p.lost % p.period
		if !p.voiced && p.lost/p.period%2 == 0 {
			pos = p.period - 1 - pos
		}
		for c := 0; c < channels; c++ {
			x := int32(tail[pos*channels+c])
			dst[i*channels+c] = int16(x * int32(p.fade-p.lost) / int32(p.fade))
		}
		p.lost++
	}
}

func (p *pcmPLC) decoded(pcm []int16, rate, channels int) {
	if p.lost != 0 {
		// Crossfade from the predicted continuation to the first good
		// packet. Do not mix pre-loss history into the next pitch search.
		var predicted [120 * 2]int16
		n := min(rate/400, len(pcm)/channels)
		p.conceal(predicted[:n*channels], rate, channels)
		for i := 0; i < n; i++ {
			for c := 0; c < channels; c++ {
				j := i*channels + c
				x, y := int32(predicted[j]), int32(pcm[j])
				pcm[j] = int16((x*int32(n-i-1) + y*int32(i+1)) / int32(n))
			}
		}
		*p = pcmPLC{}
	}
	p.remember(pcm, rate, channels)
}
