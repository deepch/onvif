package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

const rtspDialTimeout = 5 * time.Second

// viewer is the RTSP client this process plays. Stop and a dropped
// websocket close it. A ReadPacket error closes it too, except a codec
// data change, which attaches the replacement client instead. The old
// client is left open: Close would close the connection they share.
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
	a.playPackets(v, rtspPlay{client}, conn, mux, init, password, time.Now())
}

// playClient is the RTSP client the play loop reads. *rtsp.Client is the
// production one. HandleCodecDataChange returns the copy whose parameter
// sets were rebuilt; the flags on the client that raised the error stay set.
type playClient interface {
	ReadPacket() (av.Packet, error)
	Streams() ([]av.CodecData, error)
	HandleCodecDataChange() (playClient, error)
	rtsp() *rtsp.Client
}

// rtspPlay is the dialed *rtsp.Client. The outer HandleCodecDataChange
// hides the promoted method so the loop receives the copy as a playClient.
type rtspPlay struct{ *rtsp.Client }

func (p rtspPlay) HandleCodecDataChange() (playClient, error) {
	next, err := p.Client.HandleCodecDataChange()
	if err != nil || next == nil {
		return nil, err
	}
	return rtspPlay{next}, nil
}

func (p rtspPlay) rtsp() *rtsp.Client { return p.Client }

func (a *app) playPackets(v *viewer, src playClient, conn io.Writer, mux *liveMuxer, init []byte, password string, playStart time.Time) {
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			// RTP parameter sets replaced the SDP ones. The change flags
			// are cleared only on the copy, so the next read must use that
			// copy. DESCRIBE and SETUP are not repeated. The init segment
			// is rebuilt by the fragmenter already sent to the page.
			if errors.Is(err, rtsp.ErrCodecDataChange) && !v.stopping() {
				next, herr := src.HandleCodecDataChange()
				if herr != nil {
					a.record("RTSPRead", playStart, herr, password)
					return
				}
				if next == nil {
					a.record("RTSPRead", playStart, err, password)
					return
				}
				v.attach(next.rtsp())
				if v.stopping() {
					return
				}
				streams, serr := next.Streams()
				if serr != nil {
					a.record("RTSPRead", playStart, serr, password)
					return
				}
				if serr = mux.frag.SetCodecData(streams); serr != nil {
					a.record("RTSPRead", playStart, serr, password)
					return
				}
				newCodec := ""
				for _, cd := range streams {
					codec, ok := codecString(cd)
					if ok {
						newCodec = codec
						break
					}
				}
				if newCodec == "" {
					a.record("RTSPRead", playStart, errNoVideo, password)
					return
				}
				_, _, newInit := mux.frag.MovieHeader()
				if bytes.Equal(newInit, init) {
					a.record("RTSPRead", playStart, err, password)
					return
				}
				if werr := wsutil.WriteServerText(conn, []byte(newCodec)); werr != nil {
					a.record("MSEHeader", playStart, werr, password)
					return
				}
				if werr := wsutil.WriteServerBinary(conn, newInit); werr != nil {
					a.record("MSEHeader", playStart, werr, password)
					return
				}
				// Do not carry pending samples or timestamps into a new MediaSource.
				fresh, _, _, freshErr := newLiveMuxer(streams)
				if freshErr != nil {
					a.record("RTSPRead", playStart, freshErr, password)
					return
				}
				*mux = *fresh
				src = next
				init = newInit
				continue
			}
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
	if !sameCamera(a.endpoint, a.stream) {
		return nil, "", a.password, errors.New("stream host differs from camera")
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
