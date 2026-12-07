# onvif

`github.com/deepch/onvif` es un cliente ONVIF para Go. Requiere Go 1.26.0. La licencia es MIT.

Los bindings generados cubren el conjunto WSDL de ONVIF 26.06: 614 operaciones de servicio más 13 operaciones de notificación, junto con un runtime escrito a mano. La conformidad de Profile es un fragmento de esa superficie. El diseño está en [ARCHITECTURE.md](../../ARCHITECTURE.md).

## Instalación

```
go get github.com/deepch/onvif
```

## Sesión

`Open` guarda el endpoint del dispositivo y no hace dial. `Connect` autentica cuando el dispositivo lo pide y después enlaza las direcciones de servicio de `GetServices`. Las credenciales vacías permanecen anónimas.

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

`examples/connect` lee `-addr`, `-username` y `-password`, llama a `Open` y a `Connect`, e imprime los servicios enlazados, los perfiles en caché y un URI de stream.

## Perfiles

`Profiles` obtiene la lista de medios una vez y la guarda en caché. Una llamada posterior a `Profiles` no envía `GetProfiles`. `RefreshProfiles` la obtiene de nuevo. `Stream` pide `GetStreamUri` para un perfil que quien llama ya tiene.

Media2 (`http://www.onvif.org/ver20/media/wsdl`) se usa cuando ese espacio de nombres está enlazado. En caso contrario, la fachada usa Media (`http://www.onvif.org/ver10/media/wsdl`). Un token permanece en el servicio que lo emitió.

## Descubrimiento

`Discover.Probe` es la llamada pública de descubrimiento. Usa una conexión de paquetes que proporciona quien llama. El barrido de subred permanece apagado salvo que quien llama lo establezca.

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` es esa llamada. No enlaza UDP 3702.

## Eventos

Los eventos son un pull-point explícito: crear, extraer, renovar, cancelar la suscripción. `Connect` no se suscribe.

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

`examples/events` ejecuta esa secuencia en una sesión conectada.

## tools/ui

[`tools/ui`](../../tools/ui) es un programa local para Windows y Mac. Es un módulo aparte. No es un ejemplo.
