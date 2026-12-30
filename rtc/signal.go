// Package rtc implements the video subset of ONVIF WebRTC 26.06.
// A device and a viewer register with a trusted signaling service over WSS.
// Media flows directly between peers or through a negotiated relay.
package rtc

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/deepch/onvif/internal/wss"
	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

const protocol = "webrtc.onvif.org"

// Signaling holds credentials for one connection. Only use a trusted service,
// since the service supplies peer addresses and ICE servers.
type Signaling struct {
	URL, Token string
	TLS        *tls.Config
	// API optionally restricts network interfaces and codecs.
	API *webrtc.API
	// Registered receives the endpoint ID. Return promptly.
	Registered func(string)
}

type params struct {
	Subprotocols  []string                 `json:"subprotocols,omitempty"`
	ID            string                   `json:"id,omitempty"`
	Authorization string                   `json:"authorization,omitempty"`
	Peer          string                   `json:"peer,omitempty"`
	Profile       string                   `json:"profile,omitempty"`
	Session       string                   `json:"session,omitempty"`
	Servers       []webrtc.ICEServer       `json:"iceServers,omitempty"`
	Expiry        *int                     `json:"expiryTimeSeconds,omitempty"`
	Offer         string                   `json:"offer,omitempty"`
	Answer        string                   `json:"answer,omitempty"`
	Candidate     *webrtc.ICECandidateInit `json:"candidate,omitempty"`
}
type fault struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Session string `json:"session,omitempty"`
}
type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  *params         `json:"params,omitempty"`
	Result  *params         `json:"result,omitempty"`
	Error   *fault          `json:"error,omitempty"`
}
type socket struct {
	*websocket.Conn
	mu sync.Mutex
}

func (c *socket) send(m message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	m.Version = "2.0"
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.WriteJSON(m)
}

var errProtocol = errors.New("rtc: invalid signaling message")

func (c *socket) read() (message, error) {
	var m message
	kind, b, e := c.ReadMessage()
	if e != nil {
		return m, e
	}
	if kind != websocket.TextMessage {
		return m, errProtocol
	}
	return parseMessage(b)
}
func parseMessage(b []byte) (message, error) {
	var m message
	if json.Unmarshal(b, &m) != nil || m.Version != "2.0" {
		return m, errProtocol
	}
	if m.Error != nil {
		return m, fmt.Errorf("rtc: signaling error %d", m.Error.Code)
	}
	if m.Method != "" {
		if m.Params == nil || m.Result != nil {
			return m, errProtocol
		}
	} else if m.Result == nil || len(m.ID) == 0 {
		return m, errProtocol
	}
	return m, nil
}
func (c *socket) request(id, method string, p params) error {
	return c.send(message{ID: json.RawMessage(id), Method: method, Params: &p})
}
func (c *socket) result(id string) (params, error) {
	m, e := c.read()
	if e != nil {
		return params{}, e
	}
	if m.Result == nil || string(m.ID) != id {
		return params{}, errProtocol
	}
	return *m.Result, nil
}

// Publish registers as a device for one viewer, offering a send-only H.264
// track. The caller supplies encoded media and handles RTCP feedback via sender.
// An empty profile in a connect request selects this default profile.
func (s Signaling) Publish(ctx context.Context, profile string, track webrtc.TrackLocal, ready func(*webrtc.RTPSender)) error {
	if track == nil || track.Kind() != webrtc.RTPCodecTypeVideo {
		return errors.New("rtc: video track required")
	}
	return s.run(ctx, "", profile, track, ready, nil, Media{})
}

// MaintainPublisher registers again after each disconnect. Supply a fresh
// credential per attempt when refresh is non-nil. Callbacks must return promptly.
func (s Signaling) MaintainPublisher(ctx context.Context, profile string, track webrtc.TrackLocal, ready func(*webrtc.RTPSender), refresh func(context.Context) (string, error), report func(error)) error {
	return wss.Maintain(ctx, func(ctx context.Context) error {
		if refresh != nil {
			token, e := refresh(ctx)
			if e != nil {
				return e
			}
			s.Token = token
		}
		return s.Publish(ctx, profile, track, ready)
	}, report)
}

// View requests a device profile. The callback runs on the media reader
// goroutine. Read RTP until closure. Cancel ctx to stop.
func (s Signaling) View(ctx context.Context, peer, profile string, receive func(*webrtc.TrackRemote, *webrtc.RTPReceiver)) error {
	if peer == "" || receive == nil {
		return errors.New("rtc: peer and receiver required")
	}
	return s.run(ctx, peer, profile, nil, nil, receive, Media{})
}

// Call runs a video session with optional bidirectional encoded audio and metadata.
func (s Signaling) Call(ctx context.Context, m Media) error {
	if (m.Peer == "") != (m.Video != nil) || m.Video != nil && m.Video.Kind() != webrtc.RTPCodecTypeVideo || m.Audio != nil && m.Audio.Kind() != webrtc.RTPCodecTypeAudio || m.Peer != "" && m.Receive == nil {
		return errors.New("rtc: invalid media role or track")
	}
	var track webrtc.TrackLocal
	if m.Video != nil {
		track = m.Video
	}
	return s.run(ctx, m.Peer, m.Profile, track, m.Ready, m.Receive, m)
}

func (s Signaling) run(parent context.Context, peer, profile string, track webrtc.TrackLocal, ready func(*webrtc.RTPSender), receive func(*webrtc.TrackRemote, *webrtc.RTPReceiver), media Media) (err error) {
	if s.Token == "" {
		return errors.New("rtc: access token required")
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	conn, e := wss.Dial(ctx, s.URL, protocol, s.Token, s.TLS)
	if e != nil {
		return e
	}
	c := &socket{Conn: conn}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	defer func() {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
	}()
	if e = c.request("1", "register", params{}); e != nil {
		return e
	}
	reg, e := c.result("1")
	if e != nil {
		return e
	}
	if reg.ID == "" {
		return errProtocol
	}
	if s.Registered != nil {
		s.Registered(reg.ID)
	}
	var session params
	if track != nil {
		m, e := c.read()
		if e != nil {
			return e
		}
		if m.Method != "connect" || len(m.ID) == 0 || m.Params.Session == "" {
			return errProtocol
		}
		session = *m.Params
		if session.Profile != "" && session.Profile != profile {
			_ = c.send(message{ID: m.ID, Error: &fault{Code: 480, Message: "Profile unavailable"}})
			return errors.New("rtc: unavailable profile")
		}
		if e = c.send(message{ID: m.ID, Result: &params{}}); e != nil {
			return e
		}
	} else {
		if e = c.request("2", "connect", params{Peer: peer, Profile: profile, Authorization: s.Token}); e != nil {
			return e
		}
		session, e = c.result("2")
		if e != nil {
			return e
		}
		if session.Session == "" {
			return errProtocol
		}
	}
	if session.Expiry != nil {
		if *session.Expiry <= 0 || int64(*session.Expiry) > int64((1<<63-1)/time.Second) {
			return errProtocol
		}
		timer := time.AfterFunc(time.Duration(*session.Expiry)*time.Second, func() { cancel(context.DeadlineExceeded) })
		defer timer.Stop()
	}
	ms := &metadataState{Media: media}
	cfg := webrtc.Configuration{ICEServers: session.Servers, AlwaysNegotiateDataChannels: track != nil && ms.MetadataReady != nil}
	var pc *webrtc.PeerConnection
	if s.API == nil {
		pc, e = webrtc.NewPeerConnection(cfg)
	} else {
		pc, e = s.API.NewPeerConnection(cfg)
	}
	if e != nil {
		return e
	}
	defer pc.Close()
	var sender *webrtc.RTPSender
	if track != nil {
		trans, e := pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
		if e != nil {
			return e
		}
		sender = trans.Sender()
	}
	if receive != nil {
		pc.OnTrack(receive)
	}
	pc.OnDataChannel(ms.incoming)
	if media.Audio != nil {
		direction := webrtc.RTPTransceiverDirectionSendrecv
		if receive == nil {
			direction = webrtc.RTPTransceiverDirectionSendonly
		}
		trans, err := pc.AddTransceiverFromTrack(media.Audio, webrtc.RTPTransceiverInit{Direction: direction})
		if err != nil {
			return err
		}
		go ReadFeedback(trans.Sender(), nil)
	}

	var once sync.Once
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			if ready != nil {
				once.Do(func() { ready(sender) })
			}
		case webrtc.PeerConnectionStateFailed:
			cancel(errors.New("rtc: peer failed"))
		}
	})
	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		var v webrtc.ICECandidateInit
		if candidate != nil {
			v = candidate.ToJSON()
		}
		if e := c.request("", "trickle", params{Session: session.Session, Candidate: &v}); e != nil {
			cancel(e)
		}
	})
	if track != nil {
		offer, e := pc.CreateOffer(nil)
		if e != nil {
			return e
		}
		if e = pc.SetLocalDescription(offer); e != nil {
			return e
		}
		if e = c.request("3", "invite", params{Session: session.Session, Offer: trickleSDP(offer.SDP), Subprotocols: ms.offer()}); e != nil {
			return e
		}
	}
	return exchange(c, pc, session.Session, track != nil, ms)
}

func trickleSDP(s string) string {
	if strings.Contains(s, "a=ice-options:trickle") {
		return s
	}
	return strings.Replace(s, "\r\nm=", "\r\na=ice-options:trickle\r\nm=", 1)
}

func exchange(c *socket, pc *webrtc.PeerConnection, session string, publisher bool, ms *metadataState) error {
	var early []webrtc.ICECandidateInit
	for {
		m, e := c.read()
		if e != nil {
			return e
		}
		if m.Params != nil && m.Params.Session != session {
			return errProtocol
		}
		if m.Method == "trickle" {
			if m.Params.Candidate == nil {
				return errProtocol
			}
			if pc.RemoteDescription() == nil {
				if len(early) >= 128 {
					return errProtocol
				}
				early = append(early, *m.Params.Candidate)
			} else if e = pc.AddICECandidate(*m.Params.Candidate); e != nil {
				return e
			}
			continue
		}
		if pc.RemoteDescription() != nil {
			return errProtocol
		}
		if publisher {
			if m.Result == nil || string(m.ID) != "3" || m.Result.Answer == "" {
				return errProtocol
			}
			ms.agreed.Store(slices.Contains(m.Result.Subprotocols, metadataProtocol))
			e = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: m.Result.Answer})
		} else {
			if m.Method != "invite" || len(m.ID) == 0 || m.Params.Offer == "" {
				return errProtocol
			}
			e = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: m.Params.Offer})
		}
		if e != nil {
			return e
		}
		for _, candidate := range early {
			if e = pc.AddICECandidate(candidate); e != nil {
				return e
			}
		}
		early = nil
		if !publisher {
			protocols, err := ms.accept(pc, m.Params.Subprotocols)
			if err != nil {
				return err
			}
			answer, e := pc.CreateAnswer(nil)
			if e != nil {
				return e
			}
			if e = pc.SetLocalDescription(answer); e != nil {
				return e
			}
			if e = c.send(message{ID: m.ID, Result: &params{Answer: trickleSDP(answer.SDP), Subprotocols: protocols}}); e != nil {
				return e
			}
		}
	}
}
