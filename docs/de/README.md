# onvif

[English](../../README.md) · [Русский](../ru/README.md) · [简体中文](../zh/README.md) · [Español](../es/README.md) · [Português (Brasil)](../pt/README.md) · **Deutsch** · [Français](../fr/README.md) · [हिन्दी](../hi/README.md) · [العربية](../ar/README.md) · [বাংলা](../bn/README.md) · [اردو](../ur/README.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](../../go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/onvif.svg)](https://pkg.go.dev/github.com/deepch/onvif)
[v0.7.0](https://github.com/deepch/onvif/releases/tag/v0.7.0) · [MIT](../../LICENSE)

Go-Bibliothek für ONVIF-Kameras und Zutrittskontrolle. Das SDK sucht Geräte, konfiguriert Medien, steuert PTZ und liest Ereignisse und Aufzeichnungen. Das lokale Programm öffnet die Kameradiagnose im Browser. Die generierten Bindungen für ONVIF 26.06 umfassen 614 Dienstoperationen und 13 Benachrichtigungsoperationen.

![Lokale virtuelle Kamera mit Standbild, Video und Bewegungsereignissen](../../doc/img/devices.png)
![H.264-Livebild](../../doc/img/live.png)
![Media2-Dienst](../../doc/img/section.png)

Observatory ist eine lokale virtuelle Kamera mit einer synthetisch erzeugten Landschaft.

## v0.7.0

Seit v0.6.0 stehen Wiedergabe ab einem UTC-Zeitpunkt und Live-Metadaten zur Verfügung. v0.7.0 ergänzt UDP, TCP oder HTTP-Tunnel, absolute PTZ-Positionen, die Suche im Ereignisarchiv, MQTT, umgekehrte WSS-Verbindungen und WebRTC mit H.264. Für MPEG-4 Part 2 benötigt Diagnostics FFmpeg.

[SDK](../coverage.md) · [RTSP](../playback.md) · [WSS / WebRTC](../uplink.md) · [API](../../example_test.go) · [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) · [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC)

### [ONVIF + RTSP · 127.0.0.1](../virtual.md)

Die Tests im Stammverzeichnis starten. Der zweite Befehl stellt eine virtuelle Kamera für eine Minute bereit. In einem zweiten Terminal die Oberfläche starten und die ausgegebene SOAP-Adresse unter **Open** ohne Zugangsdaten öffnen.

```sh
go test -count=1 -run '^Example|^TestLoopbackCamera$' . ./virtual
ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual
```

```sh
(cd tools/ui && go run . -saved "")
```

## Schnellstart

Für Windows, macOS oder Linux das passende Archiv von [Releases](https://github.com/deepch/onvif/releases) entpacken und im Terminal starten.

```sh
./onvif-ui -saved ""
```

Öffnen Sie die angezeigte Adresse im Browser. Mit **Open** öffnen Sie eine bekannte Adresse, mit **Search** suchen Sie Geräte im lokalen Netz. Die Oberfläche lauscht nur auf Loopback. Ohne `-saved ""` speichert die Anwendung die letzte erfolgreiche Anmeldung lokal. Bei einem belegten Port hilft `-addr 127.0.0.1:8788`.

### Aus dem Quellcode starten

Go 1.26.0 oder neuer.

```sh
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run . -saved ""
```

Das UI hat ein eigenes Go-Modul. Im selben Verzeichnis erzeugt `CGO_ENABLED=0 go build -o onvif-ui .` eine lokale Binärdatei.

## SDK installieren

Im Go-Modul Ihrer Anwendung ausführen.

```sh
go get github.com/deepch/onvif@v0.7.0
```

## Sitzung

`Open` speichert den Endpunkt. Erst `Connect` verbindet sich mit der Kamera und bindet die von `GetServices` gelieferten Dienste. Ohne Zugangsdaten bleibt die Sitzung anonym.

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

## Profile und Ereignisse

Ist `GetProfiles` in Media2 nicht verfügbar und liefert `ErrActionNotSupported`, nutzt das SDK Media. Ein erfolgreicher Aufruf von `Connect` leert den Profilcache. Mit `WatchEvents` lesen Sie Ereignisse einer Sitzung. Beenden Sie den Kontext vor dem Schließen der Sitzung. Nach einem Verbindungsabbruch können Ereignisse fehlen oder mehrfach eintreffen.

## Geräte suchen

Der Aufrufer stellt für WS-Discovery den UDP-Socket bereit und schließt ihn anschließend. Die [SDK-Beispiele](../../example_test.go) verwenden eine simulierte Kamera und benötigen keine Suche im Netz.

## Diagnose

Im Archiv einen UTC-Zeitpunkt auswählen und **Play archive** drücken. **Watch profile metadata** zeigt Ereignisthemen und Analysedaten. Vor einer Änderung an mehreren Kameras zuerst die Vorschau prüfen. Nach einem Fehler die tatsächlich übernommenen Änderungen kontrollieren. Es gibt keine automatische Rücknahme. Berichte und XML können vertrauliche Daten enthalten.
