package rtc

import (
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// H264Track creates a video source for encoded Annex B samples. Include SPS
// and PPS with random access frames and supply each sample's duration.
func H264Track() (*webrtc.TrackLocalStaticSample, error) {
	return webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", "camera")
}

// ReadFeedback drains RTCP until the sender closes. Run it in a goroutine
// from Publish's ready callback. requestKeyframe should signal the encoder.
func ReadFeedback(sender *webrtc.RTPSender, requestKeyframe func()) error {
	for {
		packets, _, e := sender.ReadRTCP()
		if e != nil {
			return e
		}
		for _, packet := range packets {
			switch packet.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if requestKeyframe != nil {
					requestKeyframe()
				}
			}
		}
	}
}
