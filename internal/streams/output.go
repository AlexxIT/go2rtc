package streams

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/AlexxIT/go2rtc/internal/app"
)

// OutputHandler runs a stream output using stdin and stdout.
type OutputHandler func(stream *Stream, query url.Values, r io.ReadCloser, w io.WriteCloser) error

var outputHandlers = map[string]OutputHandler{}

func HandleOutputFunc(format string, handler OutputHandler) {
	outputHandlers[format] = handler
}

func Start() {
	if app.Output == "" {
		return
	}

	if err := output(app.Output, os.Stdin, os.Stdout); err != nil {
		log.Fatal().Err(err).Send()
	}
	os.Exit(0)
}

func output(target string, r io.ReadCloser, w io.WriteCloser) error {
	name, rawQuery, _ := strings.Cut(target, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return err
	}

	stream := Get(name)
	if stream == nil {
		return fmt.Errorf("output: stream not found: %s", name)
	}

	format := query.Get("format")
	if format == "" {
		format = "nut"
	}
	query.Del("format")

	handler := outputHandlers[format]
	if handler == nil {
		return fmt.Errorf("output: unsupported format: %s", format)
	}

	return handler(stream, query, r, w)
}
