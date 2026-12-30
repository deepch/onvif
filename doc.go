// Package onvif is a client for ONVIF cameras.
//
// A complete client is generated bindings for every operation in the
// ONVIF 26.06 WSDL set plus a hand-written runtime. Open stores the
// device endpoint. Connect calls the device service over SOAP 1.2 and
// binds each advertised service URL. See ARCHITECTURE.md.
//
// The root package uses the standard library. The uplink and rtc packages
// provide device-initiated connections. Both require verified TLS for WSS.
package onvif
