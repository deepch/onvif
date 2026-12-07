package discover

import (
	"net/netip"
	"slices"
	"strings"
)

// Device is one target service learned from Hello or ProbeMatches.
type Device struct {
	Endpoint        EndpointReference
	Types           []string
	Scopes          []string
	ScopeMatchBy    string
	XAddrs          []string
	MetadataVersion uint64
	HasMetadata     bool
	AppSequence     AppSequence
	// Source is the address that answered.
	Source netip.Addr
}

// Catalog is the set of target services heard from one exchange.
//
// Bye removes a service only when its AppSequence is strictly newer than
// the stored announcement. An older Bye, a Bye with the same message
// number, and a Bye from another sequence leave a newer announcement in
// place. Message numbers are compared only inside one InstanceId and one
// SequenceId. An omitted SequenceId is the null sequence.
type Catalog struct {
	devices map[string]Device
}

// NewCatalog returns an empty catalog.
func NewCatalog() *Catalog {
	return &Catalog{devices: make(map[string]Device)}
}

// Observe applies one discovery message.
// source is the address that sent the datagram. nat rewrites every XAddr
// host to that address. Loopback and empty hosts are rewritten either way.
func (c *Catalog) Observe(msg Message, source netip.Addr, nat bool) {
	if c == nil {
		return
	}
	if c.devices == nil {
		c.devices = make(map[string]Device)
	}
	if source.IsValid() {
		source = source.Unmap()
	}
	switch msg.Kind {
	case KindHello, KindProbeMatches:
		for _, match := range msg.Matches {
			c.announce(match, msg.AppSequence, source, nat)
		}
	case KindBye:
		for _, match := range msg.Matches {
			c.bye(match.Endpoint.Address, msg.AppSequence)
		}
	}
}

func (c *Catalog) announce(match Match, seq AppSequence, source netip.Addr, nat bool) {
	key := match.Endpoint.Address
	if key == "" {
		return
	}
	if prev, ok := c.devices[key]; ok {
		switch sequenceOrder(seq, prev.AppSequence) {
		case seqOlder, seqUnordered:
			return
		}
	}
	c.devices[key] = Device{
		Endpoint:        match.Endpoint,
		Types:           copyStrings(match.Types),
		Scopes:          copyStrings(match.Scopes),
		ScopeMatchBy:    match.ScopeMatchBy,
		XAddrs:          rewriteAll(match.XAddrs, source, nat),
		MetadataVersion: match.MetadataVersion,
		HasMetadata:     match.HasMetadata,
		AppSequence:     seq,
		Source:          source,
	}
}

func (c *Catalog) bye(address string, seq AppSequence) {
	if address == "" {
		return
	}
	prev, ok := c.devices[address]
	if !ok {
		return
	}
	// A Bye removes the service only when it is strictly newer. The stored
	// announcement stays when it is newer, equal, or not ordered against
	// this Bye.
	if sequenceOrder(seq, prev.AppSequence) != seqNewer {
		return
	}
	delete(c.devices, address)
}

// Devices returns the services still present, ordered by endpoint address.
// The caller owns the slice and the copies inside it.
func (c *Catalog) Devices() []Device {
	if c == nil || len(c.devices) == 0 {
		return nil
	}
	out := make([]Device, 0, len(c.devices))
	for _, dev := range c.devices {
		dev.Types = copyStrings(dev.Types)
		dev.Scopes = copyStrings(dev.Scopes)
		dev.XAddrs = copyStrings(dev.XAddrs)
		out = append(out, dev)
	}
	slices.SortFunc(out, func(a, b Device) int {
		return strings.Compare(a.Endpoint.Address, b.Endpoint.Address)
	})
	return out
}

type seqOrder int

const (
	seqOlder seqOrder = iota
	seqSame
	seqNewer
	seqUnordered
)

// sequenceOrder compares incoming with stored.
// A higher InstanceId is newer. MessageNumber is ordered only when the
// InstanceId and the SequenceId are the same. A different SequenceId is
// another sequence, and the two announcements are not ordered.
func sequenceOrder(incoming, stored AppSequence) seqOrder {
	if !stored.Present && !incoming.Present {
		return seqSame
	}
	if !stored.Present {
		return seqNewer
	}
	if !incoming.Present {
		return seqOlder
	}
	if incoming.InstanceID != stored.InstanceID {
		if incoming.InstanceID > stored.InstanceID {
			return seqNewer
		}
		return seqOlder
	}
	if incoming.SequenceID != stored.SequenceID {
		return seqUnordered
	}
	switch {
	case incoming.MessageNumber > stored.MessageNumber:
		return seqNewer
	case incoming.MessageNumber < stored.MessageNumber:
		return seqOlder
	default:
		return seqSame
	}
}

func rewriteAll(in []string, source netip.Addr, nat bool) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, raw := range in {
		out[i] = RewriteXAddr(raw, source, nat)
	}
	return out
}

func copyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
