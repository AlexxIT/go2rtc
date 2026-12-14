package mjpeg

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/api/ws"
	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/ffmpeg"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/ascii"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/magic"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
	"github.com/AlexxIT/go2rtc/pkg/mpjpeg"
	"github.com/AlexxIT/go2rtc/pkg/xnet"
	"github.com/AlexxIT/go2rtc/pkg/y4m"
	"github.com/rs/zerolog"
)

func Init() {
	api.HandleFunc("api/frame.jpeg", handlerKeyframe)
	api.HandleFunc("api/stream.mjpeg", handlerStream)
	api.HandleFunc("api/stream.ascii", handlerStream)
	api.HandleFunc("api/stream.y4m", apiStreamY4M)

	ws.HandleFunc("mjpeg", handlerWS)

	log = app.GetLogger("mjpeg")
}

var log zerolog.Logger

const (
	keyframeTimeout       = 15 * time.Second
	homeKitSnapshotWidth  = 1920
	homeKitSnapshotHeight = 1080
)

// noinspection DuplicatedCode
func handlerKeyframe(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	stream, _ := streams.GetOrPatch(query)
	if stream == nil {
		http.Error(w, api.StreamNotFound, http.StatusNotFound)
		return
	}

	var b []byte

	if s := query.Get("cache"); s != "" {
		if timeout, err := time.ParseDuration(s); err == nil {
			key := cacheKey(query)

			cacheMu.Lock()
			entry, found := cache[key]
			cacheMu.Unlock()

			if found && time.Since(entry.timestamp) < timeout {
				writeJPEGResponse(w, entry.payload)
				return
			}

			defer func() {
				if b == nil {
					return
				}
				entry = cacheEntry{payload: b, timestamp: time.Now()}
				cacheMu.Lock()
				if cache == nil {
					cache = map[string]cacheEntry{key: entry}
				} else {
					cache[key] = entry
				}
				cacheMu.Unlock()
			}()
		}
	}

	ctx := r.Context()
	if timeout := core.ParseDuration(query.Get("timeout"), keyframeTimeout); timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if snapshotRequestEnded(w, r.Context(), ctx) {
		return
	}
	if !hasImageTransform(query) {
		b = nativeHomeKitImage(ctx, stream.Sources())
		if snapshotRequestEnded(w, r.Context(), ctx) {
			return
		}
		if b != nil {
			writeJPEGResponse(w, b)
			return
		}
	}

	cons := magic.NewKeyframe()
	cons.WithRequest(r)

	if err := stream.AddConsumer(cons); err != nil {
		log.Error().Err(err).Caller().Send()
		return
	}

	go func() {
		<-ctx.Done()
		stream.RemoveConsumer(cons)
	}()

	once := &core.OnceBuffer{} // init and first frame
	_, _ = cons.WriteTo(once)
	b = once.Buffer()

	if len(b) == 0 {
		http.Error(w, "can't get frame", http.StatusInternalServerError)
		return
	}

	switch cons.CodecName() {
	case core.CodecH264, core.CodecH265:
		ts := time.Now()
		var err error
		if b, err = ffmpeg.JPEGWithQuery(b, query); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		log.Debug().Msgf("[mjpeg] transcoding time=%s", time.Since(ts))
	case core.CodecJPEG:
		b = mjpeg.FixJPEG(b)
	}

	writeJPEGResponse(w, b)
}

func snapshotRequestEnded(w http.ResponseWriter, requestContext, snapshotContext context.Context) bool {
	if snapshotContext.Err() == nil {
		return false
	}
	if requestContext.Err() == nil {
		http.Error(w, "snapshot timed out", http.StatusGatewayTimeout)
	}
	return true
}

func hasImageTransform(query url.Values) bool {
	for _, key := range []string{"width", "w", "height", "h", "rotate", "hardware", "hw"} {
		if query.Get(key) != "" {
			return true
		}
	}
	return false
}

func nativeHomeKitImage(ctx context.Context, sources []string) []byte {
	if len(sources) != 1 || !strings.HasPrefix(sources[0], "homekit://") || strings.Contains(sources[0], "#") {
		return nil
	}
	client, err := hap.DialContext(ctx, sources[0])
	if err != nil {
		return nil
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	image, err := client.GetImage(homeKitSnapshotWidth, homeKitSnapshotHeight)
	if err != nil {
		return nil
	}
	if _, err = jpeg.DecodeConfig(bytes.NewReader(image)); err != nil {
		return nil
	}
	return mjpeg.FixJPEG(image)
}

var cache map[string]cacheEntry
var cacheMu sync.Mutex

func cacheKey(query url.Values) string {
	params := make(url.Values, 6)
	for k, v := range query {
		switch k {
		case "src", "width", "w", "height", "h", "rotate":
			params[k] = v
		}
	}
	return params.Encode()
}

// cacheEntry represents a cached keyframe with its timestamp
type cacheEntry struct {
	payload   []byte
	timestamp time.Time
}

func writeJPEGResponse(w http.ResponseWriter, b []byte) {
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "close")
	h.Set("Pragma", "no-cache")

	if _, err := w.Write(b); err != nil {
		log.Error().Err(err).Caller().Send()
	}
}

func handlerStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		outputMjpeg(w, r)
	} else {
		inputMjpeg(w, r)
	}
}

func outputMjpeg(w http.ResponseWriter, r *http.Request) {
	src := r.URL.Query().Get("src")
	stream := streams.Get(src)
	if stream == nil {
		http.Error(w, api.StreamNotFound, http.StatusNotFound)
		return
	}

	cons := mjpeg.NewConsumer()
	cons.WithRequest(r)

	if err := stream.AddConsumer(cons); err != nil {
		log.Error().Err(err).Msg("[api.mjpeg] add consumer")
		return
	}

	h := w.Header()
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "close")
	h.Set("Pragma", "no-cache")

	if strings.HasSuffix(r.URL.Path, "mjpeg") {
		wr := mjpeg.NewWriter(w)
		_, _ = cons.WriteTo(wr)
	} else {
		cons.FormatName = "ascii"

		query := r.URL.Query()
		wr := ascii.NewWriter(w, query.Get("color"), query.Get("back"), query.Get("text"))
		_, _ = cons.WriteTo(wr)
	}

	stream.RemoveConsumer(cons)
}

func inputMjpeg(w http.ResponseWriter, r *http.Request) {
	dst := r.URL.Query().Get("dst")
	stream := streams.Get(dst)
	if stream == nil {
		http.Error(w, api.StreamNotFound, http.StatusNotFound)
		return
	}

	body := xnet.NewRequestBody(w, r)
	rd := core.NewTimeoutReader(body, core.ConnDeadline)
	prod, _ := mpjpeg.Open(rd)
	prod.WithRequest(r)

	stream.AddProducer(prod)

	if err := prod.Start(); err != nil && err != io.EOF {
		log.Warn().Err(err).Caller().Send()
	}

	stream.RemoveProducer(prod)
}

func handlerWS(tr *ws.Transport, _ *ws.Message) error {
	stream, _ := streams.GetOrPatch(tr.Request.URL.Query())
	if stream == nil {
		return errors.New(api.StreamNotFound)
	}

	cons := mjpeg.NewConsumer()
	cons.WithRequest(tr.Request)

	if err := stream.AddConsumer(cons); err != nil {
		log.Debug().Err(err).Msg("[mjpeg] add consumer")
		return err
	}

	tr.Write(&ws.Message{Type: "mjpeg"})

	go cons.WriteTo(tr.Writer())

	tr.OnClose(func() {
		stream.RemoveConsumer(cons)
	})

	return nil
}

func apiStreamY4M(w http.ResponseWriter, r *http.Request) {
	src := r.URL.Query().Get("src")
	stream := streams.Get(src)
	if stream == nil {
		http.Error(w, api.StreamNotFound, http.StatusNotFound)
		return
	}

	cons := y4m.NewConsumer()
	cons.WithRequest(r)

	if err := stream.AddConsumer(cons); err != nil {
		log.Error().Err(err).Caller().Send()
		return
	}

	_, _ = cons.WriteTo(w)

	stream.RemoveConsumer(cons)
}
