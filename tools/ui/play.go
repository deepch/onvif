package main

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mse"
	"github.com/deepch/vdk/format/rtspv2"
)

const (
	rtspDialTimeout = 5 * time.Second
	rtspIOTimeout   = 10 * time.Second
)

// viewer is the one RTSP client this process plays. Stop and a dropped
// websocket both call RTSPClient.Close.
type viewer struct {
	mu       sync.Mutex
	client   *rtspv2.RTSPClient
	stop     chan struct{}
	stopped  bool
	closeOne sync.Once
}

func newViewer() *viewer {
	return &viewer{stop: make(chan struct{})}
}

func (v *viewer) attach(client *rtspv2.RTSPClient) {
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
	if !v.stopped {
		v.stopped = true
		close(v.stop)
	}
	v.mu.Unlock()
	v.closeClient()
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

	v, opts, password, err := a.beginPlay()
	if err != nil {
		status := http.StatusConflict
		if !errors.Is(err, errNotConnected) && !errors.Is(err, errBusy) && !errors.Is(err, errNoStream) {
			status = http.StatusBadRequest
		}
		a.write(w, status, &response{Error: err.Error()}, password)
		return
	}
	defer a.endPlay(v)

	start := time.Now()
	client, err := a.dialer()(opts)
	a.record("Play", start, err, password)
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Error: err.Error()}, password)
		return
	}
	v.attach(client)
	defer v.Close()

	select {
	case <-v.stop:
		a.write(w, http.StatusConflict, &response{Error: "stopped"}, password)
		return
	default:
	}

	// NewMuxer upgrades this response to the websocket. The first text
	// frame is the codec string and the following binary frames are fMP4.
	mux, err := mse.NewMuxer(r, w)
	if err != nil {
		a.record("Play", start, err, password)
		return
	}
	defer mux.WriteTrailer()

	header := false
	writeHeader := func() error {
		if header || !hasPlayableCodec(client.CodecData) {
			return nil
		}
		if err := mux.WriteHeader(client.CodecData); err != nil {
			return err
		}
		header = true
		return nil
	}
	if err := writeHeader(); err != nil {
		a.record("Play", start, err, password)
		return
	}

	for {
		select {
		case <-v.stop:
			return
		case sig := <-client.Signals:
			if sig == rtspv2.SignalStreamRTPStop {
				return
			}
			if err := writeHeader(); err != nil {
				a.record("Play", start, err, password)
				return
			}
		case pkt := <-client.OutgoingPacketQueue:
			select {
			case <-v.stop:
				return
			default:
			}
			if pkt == nil {
				continue
			}
			if err := writeHeader(); err != nil {
				a.record("Play", start, err, password)
				return
			}
			if !header {
				continue
			}
			if err := mux.WritePacket(*pkt); err != nil {
				a.record("Play", start, err, password)
				return
			}
		}
	}
}

func (a *app) beginPlay() (*viewer, rtspv2.RTSPClientOptions, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session == nil {
		return nil, rtspv2.RTSPClientOptions{}, a.password, errNotConnected
	}
	if a.viewer != nil {
		return nil, rtspv2.RTSPClientOptions{}, a.password, errBusy
	}
	if a.stream == "" {
		return nil, rtspv2.RTSPClientOptions{}, a.password, errNoStream
	}
	target, err := dialerURL(a.stream, a.username, a.password)
	if err != nil {
		return nil, rtspv2.RTSPClientOptions{}, a.password, err
	}
	v := newViewer()
	a.viewer = v
	return v, rtspv2.RTSPClientOptions{
		URL:                target,
		DialTimeout:        rtspDialTimeout,
		ReadWriteTimeout:   rtspIOTimeout,
		InsecureSkipVerify: a.insecure,
	}, a.password, nil
}

func (a *app) endPlay(v *viewer) {
	a.mu.Lock()
	if a.viewer == v {
		a.viewer = nil
	}
	a.mu.Unlock()
	v.Close()
}

func hasPlayableCodec(streams []av.CodecData) bool {
	for _, stream := range streams {
		if stream == nil {
			continue
		}
		switch stream.Type() {
		case av.H264, av.H265, av.AAC:
			return true
		}
	}
	return false
}
