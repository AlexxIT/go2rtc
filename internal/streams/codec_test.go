package streams

import (
	"encoding/json"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestConnectionCodecJSON(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1}
	receiver := core.NewReceiver(nil, codec)
	sender := core.NewSender(nil, codec).WithParent(receiver)
	defer receiver.Close()
	defer sender.Close()

	c := &core.Connection{
		Receivers: []*core.Receiver{receiver},
		Senders:   []*core.Sender{sender},
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}

	// The callback must also apply to codecs nested inside tracks.
	type track struct {
		Codec json.RawMessage `json:"codec"`
	}
	var got struct {
		Receivers []track `json:"receivers"`
		Senders   []track `json:"senders"`
	}
	if err = json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Receivers) != 1 || len(got.Senders) != 1 {
		t.Fatalf("missing tracks: %s", b)
	}
	for _, tr := range []track{got.Receivers[0], got.Senders[0]} {
		if want := `{"channels":1,"codec_name":"pcm_alaw","codec_type":"audio","sample_rate":"8000"}`; string(tr.Codec) != want {
			t.Fatalf("codec JSON = %s, want %s", tr.Codec, want)
		}
	}
}
