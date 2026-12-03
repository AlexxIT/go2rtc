package virtual

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetInput(t *testing.T) {
	s := GetInput("video")
	require.Equal(t, "-re -f lavfi -i testsrc=decimals=2:size=1920x1080", s)

	s = GetInput("video=testsrc2&size=4K")
	require.Equal(t, "-re -f lavfi -i testsrc2=size=3840x2160", s)
}

func TestGetInputTTS(t *testing.T) {
	s := GetInputTTS("text=hello world&voice=slt")
	require.Equal(t, `-re -f lavfi -i "flite=text='hello world':voice=slt"`, s)
}

func TestTTSVoiceValidation(t *testing.T) {
	for _, voice := range []string{"", "awb", "kal", "kal16", "rms", "slt"} {
		q := url.Values{"text": {"hello world"}, "voice": {voice}}
		s := GetInputTTS(q.Encode())
		if s == "" || voice != "" && !strings.Contains(s, ":voice="+voice) {
			t.Fatalf("valid voice %q rejected", voice)
		}
	}

	for _, voice := range []string{"unknown", "slt kal", "slt:other", `slt"`, "slt#extra"} {
		q := url.Values{"text": {"hello world"}, "voice": {voice}}
		if GetInputTTS(q.Encode()) != "" {
			t.Fatalf("invalid voice %q accepted", voice)
		}
	}

	for _, text := range []string{"", `hello"`, "hello'", `hello\`, "hello\x00"} {
		if GetInputTTS(url.Values{"text": {text}}.Encode()) != "" {
			t.Fatalf("invalid text %q accepted", text)
		}
	}

	if got := GetInputTTS(url.Values{"text": {"hello: world #1"}}.Encode()); !strings.Contains(got, `hello\: world #1`) {
		t.Fatalf("text not escaped correctly: %q", got)
	}
}
