// Package discover implements ONVIF WS-Discovery.
//
// A Probe is SOAP 1.2, WS-Addressing 2004/08, and WS-Discovery April 2005.
// mustUnderstand is set on Action and To. The body names
// dn:NetworkVideoTransmitter in http://www.onvif.org/ver10/network/wsdl and
// tds:Device in http://www.onvif.org/ver10/device/wsdl.
//
// Discover listens for ProbeMatches, Hello, and Bye. Directed unicast sends
// the Probe to one address through the packet connection the caller
// supplies. Sweep walks a subnet only when Options.SubnetSweep is set. The
// default path sends one Probe and does not walk a subnet.
//
// A loopback or empty XAddr host is rewritten to the source address that
// answered. Any other host is left as the camera wrote it unless Options.NAT
// is set.
//
// Bye removes a target service only when its AppSequence is newer than the
// announcement already stored. A newer announcement stays.
//
// The package does not open a socket and has no third-party requirements.
package discover
