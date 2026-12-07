# onvif

Complete ONVIF client for Go.

The library will cover every ONVIF service, operation, and profile, with event subscriptions, Media and Media2 (Media2 when the device offers it, Media otherwise), and full documentation.

Architecture comes before implementation. The design will follow the official ONVIF specifications and the strongest existing clients: generated bindings from the WSDL (as in [lumeohq/onvif-rs](https://github.com/lumeohq/onvif-rs) and [IOTechSystems/onvif](https://github.com/IOTechSystems/onvif)), a small hand-written facade for camera quirks (as in [mickeyzzc/onvif-go](https://github.com/mickeyzzc/onvif-go)), and an automatic Media2-to-Media fallback with pull-point events (as in [smiti1642/oxvif](https://github.com/smiti1642/oxvif)).

## License

MIT
