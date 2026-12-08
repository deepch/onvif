package main

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/deepch/vdk/format/rtsp"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

const rtspDialTimeout = 5 * time.Second

// viewer is the one RTSP client this process plays. Stop, a dropped
// websocket, and a ReadPacket error all close that client.
type viewer struct {
	mu       sync.Mutex
	client   *rtsp.Client
	stopped  bool
	closeOne sync.Once
}

func newViewer() *viewer {
	return &viewer{}
}

func (v *viewer) attach(client *rtsp.Client) {
	v.mu.Lock()
	v.client = client
	stopped := v.stopped
	v.mu.Unlock()
	if stopped {
		v.closeClient()
	}
}

func (v *viewer) Close() {
	v.mu.Lock()
	v.stopped = true
	v.mu.Unlock()
	v.closeClient()
}

func (v *viewer) stopping() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stopped
}

func (v *viewer) closeClient() {
	v.mu.Lock()
	client := v.client
	v.mu.Unlock()
	if client == nil {
		return
	}
	v.closeOne.Do(func() {
		client.Close()
	})
}

func (a *app) handleMSE(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			a.record("Play", time.Now(), fmt.Errorf("play stopped: %v", rec), a.currentPassword())
		}
	}()

	v, target, password, err := a.beginPlay()
	if err != nil {
		status := http.StatusConflict
		if !errors.Is(err, errNotConnected) && !errors.Is(err, errBusy) && !errors.Is(err, errNoStream) {
			status = http.StatusBadRequest
		}
		a.write(w, status, &response{Error: err.Error(), Step: "Play"}, password)
		return
	}
	defer a.endPlay(v)

	start := time.Now()
	client, err := a.dialer()(target, rtspDialTimeout)
	a.record("RTSPDial", start, err, password)
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "RTSPDial", Unauthorized: unauthorized(err)}, password)
		return
	}
	// vdk skips audio tracks when this is set, and still depacketizes H.265.
	// G.711 would otherwise fail the fMP4 muxer and stop the picture.
	client.DisableAudio = true
	v.attach(client)
	defer v.Close()

	if v.stopping() {
		a.write(w, http.StatusConflict, &response{Error: "stopped"}, password)
		return
	}

	streamsStart := time.Now()
	streams, err := client.Streams()
	if err != nil {
		if v.stopping() {
			a.write(w, http.StatusConflict, &response{Error: "stopped"}, password)
			return
		}
		a.record("RTSPStreams", streamsStart, err, password)
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "RTSPStreams", Unauthorized: unauthorized(err)}, password)
		return
	}

	mux, codec, init, err := newLiveMuxer(streams)
	if err != nil {
		a.record("RTSPStreams", streamsStart, err, password)
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "RTSPStreams"}, password)
		return
	}

	// The websocket carries the codec string as the first text frame, the
	// init segment, and then one binary frame per fMP4 fragment.
	conn, _, _, err := ws.UpgradeHTTP(r, w)
	if err != nil {
		a.record("Websocket", streamsStart, err, password)
		return
	}
	defer conn.Close()
	go func() {
		// Read and drop client frames. A closed page closes the RTSP
		// client, so a blocked ReadPacket returns.
		defer v.Close()
		for {
			if _, _, err := wsutil.NextReader(conn, ws.StateServerSide); err != nil {
				return
			}
		}
	}()

	if err := wsutil.WriteServerText(conn, []byte(codec)); err != nil {
		a.record("MSEHeader", streamsStart, err, password)
		return
	}
	if err := wsutil.WriteServerBinary(conn, init); err != nil {
		a.record("MSEHeader", streamsStart, err, password)
		return
	}
	a.record("RTSPStreams", streamsStart, nil, password)

	// RTSPRead and MSEWrite durations cover the whole time the picture played.
	playStart := time.Now()
	for {
		pkt, err := client.ReadPacket()
		if err != nil {
			if !v.stopping() {
				a.record("RTSPRead", playStart, err, password)
			}
			return
		}
		frag, err := mux.write(pkt)
		if err == nil && frag != nil {
			err = wsutil.WriteServerBinary(conn, frag)
		}
		if err != nil {
			if !v.stopping() {
				a.record("MSEWrite", playStart, err, password)
			}
			return
		}
	}
}

func (a *app) beginPlay() (*viewer, string, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session == nil {
		return nil, "", a.password, errNotConnected
	}
	if a.viewer != nil {
		return nil, "", a.password, errBusy
	}
	if a.stream == "" {
		return nil, "", a.password, errNoStream
	}
	target, err := dialerURL(a.stream, a.username, a.password)
	if err != nil {
		return nil, "", a.password, err
	}
	v := newViewer()
	a.viewer = v
	return v, target, a.password, nil
}

func (a *app) endPlay(v *viewer) {
	a.mu.Lock()
	if a.viewer == v {
		a.viewer = nil
	}
	a.mu.Unlock()
	v.Close()
}
