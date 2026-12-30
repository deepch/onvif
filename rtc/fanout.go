package rtc

import (
	"context"
	"errors"
	"sync"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// ErrSlowViewer indicates that a viewer exhausted its private RTP queue.
var ErrSlowViewer = errors.New("rtc: viewer RTP queue full")

// RTPFanout distributes a single encoded RTP stream. The zero value is ready.
// Use a separate fanout per track and feed packets in source order.
type RTPFanout struct {
	mu      sync.Mutex
	viewers map[*rtpViewer]struct{}
}

const viewerQueue = 64

type rtpViewer struct {
	packets chan *rtp.Packet
	dropped chan struct{}
}

// WriteRTP copies a packet for each viewer without waiting for network writes.
// Viewers with a full queue are removed. Packets sent without viewers are lost.
func (f *RTPFanout) WriteRTP(p *rtp.Packet) error {
	if p == nil || p.MarshalSize() > 65535 {
		return errors.New("rtc: invalid RTP packet size")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for v := range f.viewers {
		select {
		case v.packets <- p.Clone():
		default:
			delete(f.viewers, v)
			close(v.dropped)
		}
	}
	return nil
}

// Forward writes to one viewer until cancellation, overload or a write error.
// Pass a separate TrackLocalStaticRTP.WriteRTP for each viewer. The caller
// must unblock an outstanding write on cancellation, e.g. by closing the peer.
func (f *RTPFanout) Forward(ctx context.Context, write func(*rtp.Packet) error) error {
	if write == nil {
		return errors.New("rtc: missing RTP writer")
	}
	v := &rtpViewer{packets: make(chan *rtp.Packet, viewerQueue), dropped: make(chan struct{})}
	f.mu.Lock()
	if f.viewers == nil {
		f.viewers = make(map[*rtpViewer]struct{})
	}
	f.viewers[v] = struct{}{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.viewers, v)
		f.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-v.dropped:
			return ErrSlowViewer
		case pkt := <-v.packets:
			select {
			case <-v.dropped:
				return ErrSlowViewer
			default:
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := write(pkt); err != nil {
				return err
			}
		}
	}
}

// PublishH264 runs one authorized signaling pair and forwards H.264 RTP
// until the viewer leaves, the context ends or forwarding fails. The optional
// keyframe callback handles RTCP feedback and must be safe for concurrent use.
func (f *RTPFanout) PublishH264(parent context.Context, signal Signaling, profile string, keyframe func()) error {
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
	}, "video", "camera")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	return signal.Publish(ctx, profile, track, func(sender *webrtc.RTPSender) {
		go ReadFeedback(sender, keyframe)
		go func() { cancel(f.Forward(ctx, track.WriteRTP)) }()
	})
}
