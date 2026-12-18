package homekit

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/hap/tlv8"
	"github.com/stretchr/testify/require"
)

// Real RECONFIGURE from an iPhone (see HANDOFF section 3).
const reconfigure = "ARUCAQQBELa9qzmvm0YqvQ+NCiM8uI0CGQMLAQKAAgICaAEDAR4ECgMChAAEBAAAAAA="

func TestDescribeReconfigure(t *testing.T) {
	var conf camera.SelectedStreamConfiguration
	require.NoError(t, tlv8.UnmarshalBase64(reconfigure, &conf))
	require.Equal(t, uint8(camera.SessionCommandReconfigure), conf.Control.Command)
	require.Contains(t, describeConfig(&conf), "video=640x360@30 max=132kbps")
}
