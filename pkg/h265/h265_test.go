package h265

import (
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDecodeSPS(t *testing.T) {
	s := "QgEBAWAAAAMAAAMAAAMAAAMAmaAAoAgBaH+KrTuiS7/8AAQABbAgApMuADN/mAE="
	b, err := base64.StdEncoding.DecodeString(s)
	require.Nil(t, err)

	sps := DecodeSPS(b)
	require.NotNil(t, sps)
	require.Equal(t, uint16(5120), sps.Width())
	require.Equal(t, uint16(1440), sps.Height())
}

func TestDecodeSPS2(t *testing.T) {
	s := "QgEBIUAAAAMAkAAAAwAAAwCWoAUCAWlnpbkShc1AQIC4QAAAAwBAAAAFFEn/eEAOpgAV+V8IBBA="
	b, err := base64.StdEncoding.DecodeString(s)
	require.Nil(t, err)

	sps := DecodeSPS(b)
	require.NotNil(t, sps)
	require.Equal(t, uint16(640), sps.Width())
	require.Equal(t, uint16(360), sps.Height())
}

func TestGetParameterSetStartCode(t *testing.T) {
	// some cameras put an Annex B start code before each parameter set
	// https://github.com/AlexxIT/go2rtc/issues/2729
	fmtp := "profile-id=1" +
		";sprop-vps=AAAAAUABDAH//wFAAAADAAADAAADAAADAJmsCQ==" +
		";sprop-sps=AAAAAUIBASFAAAADAJAAAAMAAAMAlqAFAgFpZ6W5EoXNQECAuEAAAAMAQAAABRRJ/3hADqYAFflfCAQQ" +
		";sprop-pps=AAAAAUQBwHPATJA="

	vps, sps, pps := GetParameterSet(fmtp)
	require.Equal(t, byte(NALUTypeVPS), (vps[0]>>1)&0x3F)
	require.Equal(t, byte(NALUTypeSPS), (sps[0]>>1)&0x3F)
	require.Equal(t, "4401c073c04c90", hex.EncodeToString(pps))

	info := DecodeSPS(sps)
	require.NotNil(t, info)
	require.Equal(t, uint16(640), info.Width())
	require.Equal(t, uint16(360), info.Height())

	// hvcC: profile from the SPS and one array per parameter set
	conf := EncodeConfig(vps, sps, pps)
	require.Equal(t, "214000", hex.EncodeToString(conf[1:4]))
	require.Equal(t, byte(NALUTypeVPS), conf[23])
}
