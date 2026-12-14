package streams

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

func Start() {
	if app.Output == "" {
		return
	}

	if err := output(app.Output, os.Stdout); err != nil {
		log.Fatal().Err(err).Send()
	}
	os.Exit(0)
}

// output writes a named stream as NUT until the output fails or is stopped.
func output(target string, w io.WriteCloser) error {
	name, rawQuery, _ := strings.Cut(target, "?")
	medias, err := outputMedias(rawQuery)
	if err != nil {
		return err
	}

	stream := Get(name)
	if stream == nil {
		return fmt.Errorf("output: stream not found: %s", name)
	}

	cons := nut.NewConsumer(w, medias)
	if err = stream.AddConsumer(cons); err != nil {
		_ = cons.Stop()
		return err
	}
	defer stream.RemoveConsumer(cons)

	cons.Start()
	return cons.Wait()
}

func outputMedias(rawQuery string) ([]*core.Media, error) {
	if rawQuery == "" {
		return nil, nil // NUT defaults: one compatible video and audio track.
	}

	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, err
	}

	for key, values := range query {
		if key != core.KindVideo && key != core.KindAudio {
			return nil, fmt.Errorf("output: unsupported filter: %s", key)
		}
		if len(values) != 1 {
			return nil, fmt.Errorf("output: multiple %s tracks are not supported", key)
		}
	}

	var medias []*core.Media
	for _, kind := range []string{core.KindVideo, core.KindAudio} {
		if values, ok := query[kind]; ok {
			media := core.ParseQuery(url.Values{kind: values})[0]
			if media.MatchAll() {
				return nil, fmt.Errorf("output: multiple %s tracks are not supported", kind)
			}
			medias = append(medias, media)
		}
	}
	if len(medias) == 0 {
		return nil, fmt.Errorf("output: no media filters")
	}
	return medias, nil
}
