package onvif

// Discover is the WS-Discovery client.
//
// When it is built it speaks WS-Discovery April 2005 over SOAP 1.2 with
// WS-Addressing 2004/08, and sets mustUnderstand on Action and To. It
// probes dn:NetworkVideoTransmitter and tds:Device, and listens for Hello
// and Bye. Directed unicast targets one address. A subnet sweep exists
// only as an option and is off by default. Loopback and empty hosts are
// rewritten to the address that answered. Other hosts are left as the
// camera wrote them unless the caller opts into NAT rewrite.
type Discover struct{}
