package rtc

import (
	"bytes"
	"compress/gzip"
	"errors"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/deepch/onvif"
	"github.com/pion/webrtc/v4"
)

const metadataProtocol = "vnd.onvif.metadata+gzip"

// AudioTrack accepts already encoded PCMA, PCMU or Opus samples.
func AudioTrack(codec string) (*webrtc.TrackLocalStaticSample, error) {
	capability := webrtc.RTPCodecCapability{ClockRate: 8000, Channels: 1}
	switch strings.ToLower(codec) {
	case "pcma":
		capability.MimeType = webrtc.MimeTypePCMA
	case "pcmu":
		capability.MimeType = webrtc.MimeTypePCMU
	case "opus":
		capability.MimeType = webrtc.MimeTypeOpus
		capability.Channels = 2
		capability.ClockRate = 48000
	default:
		return nil, errors.New("rtc: unsupported audio codec")
	}
	return webrtc.NewTrackLocalStaticSample(capability, "audio", "camera")
}

// Media configures optional tracks for a single call. Set Video on the
// device and Peer on the viewer. Receive handles all incoming RTP tracks.
type Media struct {
	Peer, Profile string
	Video, Audio  *webrtc.TrackLocalStaticSample
	Receive       func(*webrtc.TrackRemote, *webrtc.RTPReceiver)
	Ready         func(*webrtc.RTPSender)
	// MetadataReady receives the device's send function after channel open.
	MetadataReady func(send func([]byte) error)
	// Metadata receives complete, parsed documents on the viewer.
	Metadata func(onvif.Metadata, error)
}
type metadataState struct {
	Media
	agreed atomic.Bool
}

func (ms *metadataState) offer() []string {
	if ms.MetadataReady != nil {
		return []string{metadataProtocol}
	}
	return nil
}
func (ms *metadataState) accept(pc *webrtc.PeerConnection, offered []string) ([]string, error) {
	if ms.Metadata == nil || !slices.Contains(offered, metadataProtocol) {
		return nil, nil
	}
	proto := metadataProtocol
	dc, e := pc.CreateDataChannel("metadata", &webrtc.DataChannelInit{Protocol: &proto})
	if e != nil {
		return nil, e
	}
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		if m.IsString || !bytes.HasPrefix(m.Data, []byte{31, 139}) {
			ms.Metadata(onvif.Metadata{}, errProtocol)
			return
		}
		var a onvif.MetadataAssembler
		doc, e := a.Push(0, true, m.Data)
		if e != nil {
			ms.Metadata(onvif.Metadata{}, e)
			return
		}
		ms.Metadata(*doc, nil)
	})
	return []string{proto}, nil
}

func (ms *metadataState) incoming(dc *webrtc.DataChannel) {
	if ms.MetadataReady == nil || !ms.agreed.Load() || dc.Protocol() != metadataProtocol {
		dc.Close()
		return
	}
	dc.OnOpen(func() {
		ms.MetadataReady(func(xml []byte) error {
			if _, e := onvif.ParseMetadata(xml); e != nil {
				return e
			}
			var b bytes.Buffer
			w := gzip.NewWriter(&b)
			if _, e := w.Write(xml); e != nil {
				return e
			}
			if e := w.Close(); e != nil {
				return e
			}
			if b.Len() > 64<<10 {
				return errors.New("rtc: metadata exceeds one 64 KiB message")
			}
			return dc.Send(b.Bytes())
		})
	})
}
