package shell

import (
	"slices"
	"testing"
)

func TestQuoteSplit(t *testing.T) {
	s := `
python "-c" 'import time
print("time", time.time())'
`
	if want, got := []string{"python", "-c", "import time\nprint(\"time\", time.time())"}, QuoteSplit(s); !((got == nil) == (want == nil) && slices.Equal(got, want)) {
		t.Fatalf("QuoteSplit(s) = %v, want %v", got, want)
	}

	s = `ffmpeg -i "video=FaceTime HD Camera" -i "DeckLink SDI (2)"`
	if want, got := []string{"ffmpeg", "-i", `video=FaceTime HD Camera`, "-i", "DeckLink SDI (2)"}, QuoteSplit(s); !((got == nil) == (want == nil) && slices.Equal(got, want)) {
		t.Fatalf("QuoteSplit(s) = %v, want %v", got, want)
	}
}
