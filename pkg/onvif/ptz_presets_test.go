package onvif

import (
	"strings"
	"testing"
)

func TestPTZPresetsResponse(t *testing.T) {
	b := string(GetPTZPresetsResponse([]string{"door", `a<b&"c"`}))
	for _, want := range []string{
		`<tptz:Preset token="door"><tt:Name>door</tt:Name></tptz:Preset>`,
		`token="a&lt;b&amp;&#34;c&#34;"`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %s in\n%s", want, b)
		}
	}
	if b = string(SetPTZPresetResponse("Preset 1")); !strings.Contains(b, `<tptz:PresetToken>Preset 1</tptz:PresetToken>`) {
		t.Errorf("SetPreset: %s", b)
	}
	if b = string(GetPTZNodeResponse("cam")); !strings.Contains(b, `<tt:MaximumNumberOfPresets>32</tt:MaximumNumberOfPresets>`) {
		t.Errorf("node: %s", b)
	}
}
