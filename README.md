# onvif

Complete ONVIF client for Go. Requires Go 1.26.0.

The library will generate bindings for every operation in the ONVIF 26.06 WSDL set (25 files, 623 operations), plus a hand-written runtime. Profile conformance is a slice of that surface. The design is in [ARCHITECTURE.md](ARCHITECTURE.md).

This revision contains the architecture and the SOAP decoder in `internal/soap`. Generated service clients, discovery, authentication, the media facade, and events are not implemented yet.

## License

MIT
