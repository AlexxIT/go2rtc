package streams

import (
	"fmt"
	"maps"
	"net/url"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/probe"
)

type Preload struct {
	stream *Stream      // Don't include the stream in JSON to avoid leaking secrets.
	Cons   *probe.Probe `json:"consumer"`
	Query  string       `json:"query"`
}

var preloads = map[string]*Preload{}
var preloadsMu sync.Mutex

func AddPreload(name, rawQuery string) error {
	if rawQuery == "" {
		rawQuery = "video&audio"
	}

	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return err
	}

	stream := Get(name)
	if stream == nil {
		return fmt.Errorf("streams: stream not found: %s", name)
	}
	cons := probe.Create("preload", query)

	if err = stream.AddConsumer(cons); err != nil {
		return err
	}

	// Keep camera I/O outside the global preload lock.
	preloadsMu.Lock()
	prev := preloads[name]
	preloads[name] = &Preload{stream: stream, Cons: cons, Query: rawQuery}
	preloadsMu.Unlock()

	if prev != nil {
		prev.stream.RemoveConsumer(prev.Cons)
	}
	return nil
}

func DelPreload(name string) error {
	preloadsMu.Lock()
	p := preloads[name]
	delete(preloads, name)
	preloadsMu.Unlock()

	if p != nil {
		p.stream.RemoveConsumer(p.Cons)
		return nil
	}

	return fmt.Errorf("streams: preload not found: %s", name)
}

func GetPreloads() map[string]*Preload {
	preloadsMu.Lock()
	defer preloadsMu.Unlock()
	return maps.Clone(preloads)
}
