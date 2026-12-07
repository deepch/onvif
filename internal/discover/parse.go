package discover

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrNotAnnouncement is returned when the SOAP body is not ProbeMatches,
// Hello, or Bye.
var ErrNotAnnouncement = errors.New("discover: message is not ProbeMatches, Hello, or Bye")

// Kind is the discovery body that was parsed.
type Kind string

const (
	// KindProbeMatches is a ProbeMatches message. Matches has one entry per
	// ProbeMatch.
	KindProbeMatches Kind = "ProbeMatches"

	// KindHello is a Hello announcement. Matches has one entry.
	KindHello Kind = "Hello"

	// KindBye is a Bye announcement. Matches has one entry.
	KindBye Kind = "Bye"
)

// AppSequence is the WS-Discovery April 2005 application sequence.
// Present is false when the header was absent. An omitted SequenceId is the
// null sequence and is stored as empty.
type AppSequence struct {
	InstanceID    uint64
	SequenceID    string
	MessageNumber uint64
	Present       bool
}

// EndpointReference is a WS-Addressing 2004/08 endpoint reference.
// Address is the stable identifier. InnerXML is the element content as
// received, so ReferenceParameters and ReferenceProperties are kept.
type EndpointReference struct {
	Address  string
	InnerXML string
}

// Match is one Hello, Bye, or ProbeMatch.
type Match struct {
	Endpoint        EndpointReference
	Types           []string
	Scopes          []string
	ScopeMatchBy    string
	XAddrs          []string
	MetadataVersion uint64
	HasMetadata     bool
}

// Message is one WS-Discovery SOAP message.
// AppSequence sits on the message. Each Match in a ProbeMatches message
// shares that sequence.
type Message struct {
	Kind        Kind
	Action      string
	MessageID   string
	RelatesTo   string
	To          string
	AppSequence AppSequence
	Matches     []Match
}

type envelopeXML struct {
	Header headerXML `xml:"Header"`
	Body   bodyXML   `xml:"Body"`
}

type headerXML struct {
	Action      string  `xml:"Action"`
	MessageID   string  `xml:"MessageID"`
	RelatesTo   string  `xml:"RelatesTo"`
	To          string  `xml:"To"`
	AppSequence *seqXML `xml:"AppSequence"`
}

type seqXML struct {
	InstanceID    uint64
	SequenceID    string
	MessageNumber uint64
}

func (s *seqXML) UnmarshalXML(dec *xml.Decoder, start xml.StartElement) error {
	for _, attr := range start.Attr {
		value := strings.TrimSpace(attr.Value)
		switch attr.Name.Local {
		case "InstanceId":
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				return fmt.Errorf("discover: AppSequence InstanceId: %w", err)
			}
			s.InstanceID = n
		case "SequenceId":
			s.SequenceID = value
		case "MessageNumber":
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				return fmt.Errorf("discover: AppSequence MessageNumber: %w", err)
			}
			s.MessageNumber = n
		}
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if _, ok := tok.(xml.EndElement); ok {
			return nil
		}
	}
}

type bodyXML struct {
	ProbeMatches *probeMatchesXML `xml:"ProbeMatches"`
	Hello        *matchXML        `xml:"Hello"`
	Bye          *matchXML        `xml:"Bye"`
}

type probeMatchesXML struct {
	Matches []matchXML `xml:"ProbeMatch"`
}

type matchXML struct {
	Endpoint        eprXML    `xml:"EndpointReference"`
	Types           string    `xml:"Types"`
	Scopes          scopesXML `xml:"Scopes"`
	XAddrs          string    `xml:"XAddrs"`
	MetadataVersion string    `xml:"MetadataVersion"`
}

type eprXML struct {
	Address  string `xml:"Address"`
	InnerXML string `xml:",innerxml"`
}

type scopesXML struct {
	MatchBy string `xml:"MatchBy,attr"`
	Value   string `xml:",chardata"`
}

// Parse reads one ProbeMatches, Hello, or Bye message.
// Prefixes are ignored. The endpoint reference, types, scopes, XAddrs, and
// AppSequence are kept.
func Parse(data []byte) (Message, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return Message{}, errors.New("discover: empty message")
	}
	var env envelopeXML
	if err := xml.Unmarshal(data, &env); err != nil {
		return Message{}, fmt.Errorf("discover: xml: %w", err)
	}
	kind, matches, err := classify(env.Body)
	if err != nil {
		return Message{}, err
	}
	msg := Message{
		Kind:      kind,
		Action:    strings.TrimSpace(env.Header.Action),
		MessageID: strings.TrimSpace(env.Header.MessageID),
		RelatesTo: strings.TrimSpace(env.Header.RelatesTo),
		To:        strings.TrimSpace(env.Header.To),
		Matches:   matches,
	}
	if env.Header.AppSequence != nil {
		msg.AppSequence = AppSequence{
			InstanceID:    env.Header.AppSequence.InstanceID,
			SequenceID:    env.Header.AppSequence.SequenceID,
			MessageNumber: env.Header.AppSequence.MessageNumber,
			Present:       true,
		}
	}
	return msg, nil
}

func classify(body bodyXML) (Kind, []Match, error) {
	kindCount := 0
	var kind Kind
	var matches []Match
	if body.ProbeMatches != nil {
		kindCount++
		kind = KindProbeMatches
		matches = convertMatches(body.ProbeMatches.Matches)
	}
	if body.Hello != nil {
		kindCount++
		kind = KindHello
		matches = convertMatches([]matchXML{*body.Hello})
	}
	if body.Bye != nil {
		kindCount++
		kind = KindBye
		matches = convertMatches([]matchXML{*body.Bye})
	}
	if kindCount != 1 {
		return "", nil, ErrNotAnnouncement
	}
	return kind, matches, nil
}

func convertMatches(in []matchXML) []Match {
	if len(in) == 0 {
		return nil
	}
	out := make([]Match, len(in))
	for i, m := range in {
		out[i] = Match{
			Endpoint: EndpointReference{
				Address:  strings.TrimSpace(m.Endpoint.Address),
				InnerXML: m.Endpoint.InnerXML,
			},
			Types:        strings.Fields(m.Types),
			Scopes:       strings.Fields(m.Scopes.Value),
			ScopeMatchBy: strings.TrimSpace(m.Scopes.MatchBy),
			XAddrs:       strings.Fields(m.XAddrs),
		}
		if s := strings.TrimSpace(m.MetadataVersion); s != "" {
			n, err := strconv.ParseUint(s, 10, 64)
			if err == nil {
				out[i].MetadataVersion = n
				out[i].HasMetadata = true
			}
		}
	}
	return out
}
