// Package onvif is a client for ONVIF cameras.
//
// A complete client is generated bindings for every operation in the
// ONVIF 26.06 WSDL set plus a hand-written runtime. Open stores the
// device endpoint. Connect calls the device service over SOAP 1.2 and
// binds each advertised service URL. See ARCHITECTURE.md.
//
// The library is English only, does not use cgo, and has no third-party
// module requirements. TLS verification stays on unless the caller passes
// a config that disables it.
package onvif
