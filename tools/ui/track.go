package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/headers"
	"github.com/deepch/onvif"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/pion/rtp"
)

type trackFrame struct {
	kind ws.OpCode
	body []byte
}
type trackRequest struct {
	Transport  onvif.StreamTransport
	Video      bool
	Generation uint64
	Recording  string
	Start      time.Time
	Profile    profileView
}

// handleTrack takes an opaque recording or profile token, never a URL from the browser.
func (a *app) handleTrack(w http.ResponseWriter, r *http.Request) {
	conn, _, _, e := ws.UpgradeHTTP(r, w)
	if e != nil {
		return
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reader := wsutil.Reader{Source: conn, State: ws.StateServerSide, MaxFrameSize: 8192}
	h, e := reader.NextFrame()
	if e != nil || !h.Fin || h.OpCode != ws.OpText {
		return
	}
	var req trackRequest
	if json.NewDecoder(&reader).Decode(&req) != nil {
		return
	}
	conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() { defer cancel(); var b [1]byte; conn.Read(b[:]) }()
	a.mu.Lock()
	s, endpoint, user, pass, gen := a.session, a.endpoint, a.username, a.password, a.generation
	a.mu.Unlock()
	fail := func(msg string) {
		conn.SetWriteDeadline(time.Now().Add(time.Second))
		_ = wsutil.WriteServerText(conn, []byte(msg))
	}
	if s == nil || gen != req.Generation {
		fail("Camera changed. Reopen diagnostics.")
		return
	}
	var raw string
	if req.Recording != "" && !req.Start.IsZero() {
		raw, e = s.ReplayWithTransport(ctx, req.Recording, req.Transport)
	} else if req.Recording == "" && req.Start.IsZero() && req.Profile.Token != "" {
		p, ok := a.cachedProfile(req.Profile.Token, req.Profile.Service)
		if !ok {
			fail("Unknown profile.")
			return
		}
		st, err := s.StreamWithTransport(ctx, p, req.Transport)
		raw, e = st.Uri, err
	}
	if e != nil || !sameCamera(endpoint, raw) {
		fail("No trusted stream available.")
		return
	}
	target, e := dialerURL(raw, user, pass)
	if e != nil {
		fail("Invalid stream address.")
		return
	}
	frames := make(chan trackFrame, 32)
	done := make(chan struct{})
	go func() { defer close(done); readTrack(ctx, target, req, frames) }()
	defer func() { cancel(); <-done }()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.quit:
			return
		case <-tick.C:
			if a.currentSession() != s {
				return
			}
		case <-done:
			fail("Stream ended or requested track unavailable.")
			return
		case frame := <-frames:
			conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
			if wsutil.WriteServerMessage(conn, frame.kind, frame.body) != nil {
				return
			}
		}
	}
}

func readTrack(ctx context.Context, target string, req trackRequest, out chan<- trackFrame) {
	start := req.Start
	metadata := start.IsZero() && !req.Video
	u, e := base.ParseURL(target)
	if e != nil {
		return
	}
	dest := (*url.URL)(u)
	port := dest.Port()
	if port == "" {
		port = "554"
		if u.Scheme == "rtsps" {
			port = "322"
		}
	}
	tcp := gortsplib.ProtocolTCP
	c := &gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: &tcp, ReadTimeout: 8 * time.Second, WriteTimeout: 5 * time.Second}
	switch req.Transport {
	case onvif.TransportUDP:
		tcp = gortsplib.ProtocolUDP
	case onvif.TransportHTTP:
		c.Tunnel = gortsplib.TunnelHTTP
	case onvif.TransportTCP:
	default:
		return
	}
	c.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
		host, p, err := net.SplitHostPort(addr)
		if err != nil || !strings.EqualFold(host, dest.Hostname()) || p != port {
			return nil, onvif.ErrDestination
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dctx, network, addr)
	}
	var interval *headers.Range
	if !start.IsZero() {
		interval = &headers.Range{Value: &headers.RangeUTC{Start: start.UTC()}}
		c.OnRequest = func(r *base.Request) {
			if r.Method == base.Play {
				r.Header["Require"] = base.HeaderValue{"onvif-replay"}
			}
		}
	}
	if c.Start() != nil {
		return
	}
	stop := context.AfterFunc(ctx, c.Close)
	defer func() { stop(); c.Close() }()
	desc, _, e := c.Describe(u)
	if e != nil {
		return
	}
	var media *description.Media
	var track format.Format
	for _, m := range desc.Medias {
		for _, f := range m.Formats {
			name, _, _ := strings.Cut(strings.ToLower(f.RTPMap()), "/")
			if metadata && (name == "vnd.onvif.metadata" || name == "vnd.onvif.metadata+gzip") || !metadata && (name == "h264" || name == "h265" || name == "jpeg" || name == "mp4v-es") {
				media, track = m, f
				break
			}
		}
		if media != nil {
			break
		}
	}
	if media == nil {
		return
	}
	if _, e = c.Setup(desc.BaseURL, media, 0, 0); e != nil {
		return
	}
	ctx, stopFrames := context.WithCancel(ctx)
	defer stopFrames()
	send := func(op ws.OpCode, b []byte) {
		select {
		case out <- trackFrame{op, b}:
		case <-ctx.Done():
		}
	}
	if metadata {
		var assembler onvif.MetadataAssembler
		var source uint32
		c.OnPacketRTP(media, track, func(p *rtp.Packet) {
			if p.SSRC != source {
				assembler = onvif.MetadataAssembler{}
				source = p.SSRC
			}
			doc, e := assembler.Push(p.SequenceNumber, p.Marker, p.Payload)
			if e != nil {
				send(ws.OpText, []byte("Metadata gap or invalid document."))
				return
			}
			if doc == nil {
				return
			}
			topics := []string{}
			for _, n := range doc.Notifications {
				if len(topics) < 16 {
					topics = append(topics, clipTopic(n.NormalizedTopic()))
				}
			}
			data, _ := json.Marshal(map[string]any{"topics": topics, "analytics": len(doc.Stream.VideoAnalytics), "ptz": len(doc.Stream.PTZ), "events": len(doc.Notifications), "issues": len(doc.Issues)})
			send(ws.OpText, data)
		})
	} else {
		cb, closeDecoder, e := videoDecoder(ctx, track, send)
		if e == nil {
			defer func() { stopFrames(); closeDecoder() }()
		} else {
			send(ws.OpText, []byte("Cannot start video decoder. MPEG-4 Part 2 requires FFmpeg."))
		}
		if e != nil {
			return
		}
		c.OnPacketRTP(media, track, cb)
	}
	if _, e = c.Play(interval); e != nil {
		return
	}
	_ = c.Wait()
}
func clipTopic(s string) string {
	if len(s) > 160 {
		return s[:160]
	}
	return s
}

func archiveDecoder(track format.Format, send func(ws.OpCode, []byte)) (func(*rtp.Packet), error) {
	var decode func(*rtp.Packet) ([][]byte, error)
	var vps, sps, pps []byte
	var hevc bool
	switch f := track.(type) {
	case *format.H264:
		d, e := f.CreateDecoder()
		if e != nil {
			return nil, e
		}
		decode = d.Decode
		sps, pps = f.SafeParams()
	case *format.H265:
		d, e := f.CreateDecoder()
		if e != nil {
			return nil, e
		}
		decode = d.Decode
		vps, sps, pps = f.SafeParams()
		hevc = true
	default:
		return nil, errors.New("unsupported archive codec")
	}
	var mux *liveMuxer
	var prev uint32
	var elapsed int64
	return func(p *rtp.Packet) {
		units, e := decode(p)
		if e != nil {
			return
		}
		key := false
		var data []byte
		for _, unit := range units {
			if len(unit) == 0 {
				continue
			}
			if hevc {
				switch (unit[0] >> 1) & 63 {
				case 32:
					vps = append([]byte(nil), unit...)
					continue
				case 33:
					sps = append([]byte(nil), unit...)
					continue
				case 34:
					pps = append([]byte(nil), unit...)
					continue
				case 16, 17, 18, 19, 20, 21:
					key = true
				}
			} else {
				switch unit[0] & 31 {
				case 7:
					sps = append([]byte(nil), unit...)
					continue
				case 8:
					pps = append([]byte(nil), unit...)
					continue
				case 5:
					key = true
				}
			}
			data = binary.BigEndian.AppendUint32(data, uint32(len(unit)))
			data = append(data, unit...)
		}
		if len(data) == 0 {
			return
		}
		if mux == nil {
			if !key || len(sps) < 4 || len(pps) == 0 || hevc && len(vps) == 0 {
				return
			}
			var cd av.CodecData
			if hevc {
				cd, e = h265parser.NewCodecDataFromVPSAndSPSAndPPS(vps, sps, pps)
			} else {
				cd, e = h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
			}
			if e != nil {
				return
			}
			var codec string
			var init []byte
			mux, codec, init, e = newLiveMuxer([]av.CodecData{cd})
			if e != nil {
				return
			}
			send(ws.OpText, []byte("codec "+codec))
			send(ws.OpBinary, init)
			prev = p.Timestamp
		}
		elapsed += int64(int32(p.Timestamp - prev))
		prev = p.Timestamp
		frag, e := mux.write(av.Packet{IsKeyFrame: key, Data: data, Time: time.Duration(elapsed) * time.Second / 90000})
		if e == nil && len(frag) > 0 {
			send(ws.OpBinary, frag)
		}
	}, nil
}
