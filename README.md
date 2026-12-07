# onvif

`github.com/deepch/onvif` is an ONVIF client for Go. It requires Go 1.26.0. The license is MIT.

Generated bindings cover the ONVIF 26.06 WSDL set: 614 service operations plus 13 notification operations, together with a hand-written runtime. Profile conformance is a slice of that surface. The design is in [ARCHITECTURE.md](ARCHITECTURE.md).

## Install

```
go get github.com/deepch/onvif
```

## Session

`Open` stores the device endpoint and does not dial. `Connect` authenticates when the device asks, then binds the service addresses from `GetServices`. Empty credentials stay anonymous.

```go
session, err := onvif.Open(onvif.Config{
    Endpoint: endpoint,
    Username: username,
    Password: password,
})
if err != nil {
    return err
}
if err := session.Connect(ctx); err != nil {
    return err
}
```

`examples/connect` reads `-addr`, `-username`, and `-password`, calls `Open` and `Connect`, and prints the bound services, the cached profiles, and one stream URI.

## Profiles

`Profiles` fetches the media list once and caches it. A later `Profiles` call does not send `GetProfiles`. `RefreshProfiles` fetches again. `Stream` asks `GetStreamUri` for a profile the caller already has.

Media2 (`http://www.onvif.org/ver20/media/wsdl`) is used when that namespace is bound. Otherwise the facade uses Media (`http://www.onvif.org/ver10/media/wsdl`). A token stays on the service that issued it.

## Discovery

`Discover.Probe` is the public discovery call. It uses a packet connection the caller supplies. The subnet sweep stays off unless the caller sets it.

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` is that call. It does not bind UDP 3702.

## Events

Events are an explicit pull-point: create, pull, renew, unsubscribe. `Connect` does not subscribe.

```go
sub, err := onvif.NewSubscription(session, onvif.SubscriptionConfig{
    Endpoint: eventXAddr,
})
if err != nil {
    return err
}
if _, err := sub.Create(ctx); err != nil {
    return err
}
if _, err := sub.Pull(ctx); err != nil {
    return err
}
if err := sub.Renew(ctx); err != nil {
    return err
}
if err := sub.Unsubscribe(ctx); err != nil {
    return err
}
```

`examples/events` runs that sequence on a connected session.

## tools/ui

[`tools/ui`](tools/ui) is a local program for Windows and Mac. It is a separate module. It is not an example.

## Translations

The sample code on every page is Go.

- [English](README.md)
- [Simplified Chinese](docs/zh/README.md)
- [Hindi](docs/hi/README.md)
- [Spanish](docs/es/README.md)
- [French](docs/fr/README.md)
- [Arabic](docs/ar/README.md)
- [Bengali](docs/bn/README.md)
- [Brazilian Portuguese](docs/pt/README.md)
- [Russian](docs/ru/README.md)
- [Urdu](docs/ur/README.md)
