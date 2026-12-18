package srtp

import (
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/stretchr/testify/require"
)

func compound(t *testing.T, pkts ...rtcp.Packet) []byte {
	b, err := rtcp.Marshal(pkts)
	require.NoError(t, err)
	return b
}

func TestCountRTCP(t *testing.T) {
	const local = 0x11223344
	s := &Session{}

	rr := func(fraction uint8, lost uint32, jitter uint32) *rtcp.ReceiverReport {
		return &rtcp.ReceiverReport{SSRC: 1, Reports: []rtcp.ReceptionReport{
			{SSRC: 999, FractionLost: 200, TotalLost: 500}, // other stream, ignored
			{SSRC: local, FractionLost: fraction, TotalLost: lost, Jitter: jitter},
		}}
	}

	s.countRTCP(compound(t, rr(0, 10, 90)), local)
	s.countRTCP(compound(t, rr(26, 25, 900), &rtcp.PictureLossIndication{SenderSSRC: 1, MediaSSRC: local}), local)
	s.countRTCP(compound(t,
		&rtcp.SenderReport{SSRC: 1, Reports: []rtcp.ReceptionReport{{SSRC: local, TotalLost: 40, Jitter: 45}}},
		&rtcp.TransportLayerNack{SenderSSRC: 1, MediaSSRC: local, Nacks: []rtcp.NackPair{{PacketID: 5}}},
		&rtcp.FullIntraRequest{SenderSSRC: 1, MediaSSRC: local},
	), local)

	st := s.Stats()
	require.Equal(t, 3, st.Reports)
	require.Equal(t, 1, st.ReportsWithLoss)
	require.Equal(t, uint8(26), st.FractionMax)
	require.Equal(t, int32(30), st.Lost())
	require.Equal(t, uint32(900), st.JitterMax)
	require.Equal(t, 1, st.PLI)
	require.Equal(t, 1, st.NACK)
	require.Equal(t, 1, st.FIR)
}

func TestCountRTCPMalformed(t *testing.T) {
	s := &Session{}
	for _, b := range [][]byte{nil, {0x80}, {0x81, 201, 0xff, 0xff}, {0x81, 201, 0, 1, 0, 0, 0, 1}, {0x40, 201, 0, 0}} {
		s.countRTCP(b, 1) // must not panic
	}
	require.Equal(t, 0, s.Stats().Reports)
}

func TestCountSentPauses(t *testing.T) {
	s := &Session{}
	s.countSent(100)
	s.lastSend = s.lastSend.Add(-time.Second)
	s.countSent(100)
	st := s.Stats()
	require.Equal(t, 2, st.SentPackets)
	require.Equal(t, 200, st.SentBytes)
	require.Equal(t, 1, st.Pauses)
	require.GreaterOrEqual(t, st.MaxGap, time.Second)
}

func TestDelSessionKeepsNewer(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	key := []byte("0123456789abcdef")
	salt := []byte("0123456789abcd")
	mk := func() *Session {
		return &Session{
			Local:  &Endpoint{Addr: "127.0.0.1", MasterKey: key, MasterSalt: salt, SSRC: 1},
			Remote: &Endpoint{Addr: "127.0.0.1", Port: 9, MasterKey: key, MasterSalt: salt, SSRC: 42},
		}
	}
	old, newer := mk(), mk()
	srv.AddSession(old)
	srv.AddSession(newer) // same remote SSRC replaces old
	srv.DelSession(old)
	require.Same(t, newer, srv.GetSession(42))
	srv.DelSession(newer)
	require.Nil(t, srv.GetSession(42))
}

func TestNTPTime(t *testing.T) {
	// 2026-12-05 00:00:00.5 UTC
	ts := time.Date(2026, 12, 5, 0, 0, 0, 500_000_000, time.UTC)
	v := ntpTime(ts)
	require.Equal(t, uint64(ts.Unix()+2208988800), v>>32)
	require.Equal(t, uint64(1)<<31, v&0xFFFFFFFF) // half a second
}
