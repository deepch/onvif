# onvif

[English](../../README.md) · [Русский](../ru/README.md) · [简体中文](../zh/README.md) · **Español** · [Português (Brasil)](../pt/README.md) · [Deutsch](../de/README.md) · [Français](../fr/README.md) · [हिन्दी](../hi/README.md) · [العربية](../ar/README.md) · [বাংলা](../bn/README.md) · [اردو](../ur/README.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](../../go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/onvif.svg)](https://pkg.go.dev/github.com/deepch/onvif)
[v0.7.0](https://github.com/deepch/onvif/releases/tag/v0.7.0) · [MIT](../../LICENSE)

Un cliente ONVIF para Go, con un pequeño programa local que encuentra cámaras, reproduce la imagen en vivo en el navegador, mueve el PTZ y abre cada servicio que la cámara informa.

<p align="center">
  <img src="../../doc/img/devices.png" alt="Cámara virtual local con instantánea, vídeo y eventos de movimiento" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="Vídeo H.264 en directo" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="Servicio Media2" width="48%">
</p>

Observatory es una cámara virtual local que muestra un paisaje sintético.

`github.com/deepch/onvif` es un cliente ONVIF para Go. Requiere Go 1.26.0. La licencia es MIT.

Los bindings generados cubren el conjunto WSDL de ONVIF 26.06: 614 operaciones de servicio más 13 operaciones de notificación, junto con un runtime escrito a mano. La conformidad de Profile es un fragmento de esa superficie.

## v0.7.0

La versión v0.6.0 añade reproducción desde una hora UTC y metadatos en directo. La v0.7.0 permite elegir UDP, TCP o un túnel HTTP, controlar la posición absoluta PTZ, buscar eventos grabados y usar MQTT, WSS inverso y WebRTC con H.264. Diagnostics requiere FFmpeg para MPEG-4 Part 2.

[SDK](../coverage.md) · [RTSP](../playback.md) · [WSS / WebRTC](../uplink.md) · [API](../../example_test.go) · [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) · [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC)

### [ONVIF + RTSP · 127.0.0.1](../virtual.md)

Ejecuta las pruebas desde la raíz del repositorio. El segundo comando inicia una cámara virtual durante un minuto. Abre la interfaz en otra terminal e introduce la dirección SOAP mostrada en **Open**, sin credenciales. Si el puerto está ocupado, añade `-addr 127.0.0.1:8788`.

```sh
go test -count=1 -run '^Example|^TestLoopbackCamera$' . ./virtual
ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual
```

```sh
(cd tools/ui && go run . -saved "")
```

### v0.5.0

Diagnostics permite comparar cámaras, exportar solo indicadores y recuentos, consultar grabaciones y ajustar la imagen de varios perfiles previa confirmación. El audio AAC-LC es opcional. Usa `-saved ""` para no guardar la contraseña.

Si GetProfiles de Media2 devuelve ErrActionNotSupported, el cliente prueba Media. Connect vacía la caché al completarse correctamente.

[Ejemplos del SDK y cobertura T/G/M](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## Inicio rápido

### Ejecutar el programa

Descarga el archivo de tu sistema desde [Releases](https://github.com/deepch/onvif/releases), descomprímelo y ejecútalo.

```
./onvif-ui -saved ""
http://127.0.0.1:8787
```

Abre la dirección impresa. Escribe el inicio de sesión de la cámara, pulsa **Search** y elige una cámara. Para abrir una cámara por dirección, escríbela, por ejemplo `127.0.0.1:8080`, y pulsa **Open**. El programa solo escucha en loopback. `-addr` elige otro puerto de loopback. Ctrl+C lo detiene.

En macOS, un binario descargado puede quedar en cuarentena. `xattr -d com.apple.quarantine onvif-ui` la quita.

### Ejecutar desde el código fuente

Go 1.26.0 o posterior.

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run . -saved ""
```

Un binario estático:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## Instalación

```
go get github.com/deepch/onvif@v0.7.0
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
defer session.Close()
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

[`tools/ui`](../../tools/ui) es un programa local para Windows, Linux y Mac. Es un módulo aparte. No es un ejemplo.
