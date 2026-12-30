# onvif

[English](../../README.md) · **Русский** · [简体中文](../zh/README.md) · [Español](../es/README.md) · [Português (Brasil)](../pt/README.md) · [Deutsch](../de/README.md) · [Français](../fr/README.md) · [हिन्दी](../hi/README.md) · [العربية](../ar/README.md) · [বাংলা](../bn/README.md) · [اردو](../ur/README.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](../../go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/onvif.svg)](https://pkg.go.dev/github.com/deepch/onvif)
[v0.7.0](https://github.com/deepch/onvif/releases/tag/v0.7.0) · [MIT](../../LICENSE)

ONVIF-клиент для Go и небольшая локальная программа, которая находит камеры, показывает живое изображение в браузере, управляет PTZ и открывает каждый сервис, о котором сообщает камера.

<p align="center">
  <img src="../../doc/img/devices.png" alt="Локальная виртуальная камера со снимком, видео и событиями движения" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="Просмотр H.264 в реальном времени" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="Сервис Media2" width="48%">
</p>

Observatory — локальная виртуальная камера с искусственно созданным пейзажем.

`github.com/deepch/onvif` — клиент ONVIF для Go. Требуется Go 1.26.0. Лицензия — MIT.

Сгенерированные привязки покрывают набор WSDL ONVIF 26.06: 614 операций сервисов плюс 13 операций уведомлений, вместе с runtime, написанным вручную. Соответствие профилю — срез этой поверхности.

## v0.7.0

В v0.6.0 появились воспроизведение архива по времени UTC и просмотр метаданных. В v0.7.0 можно выбрать UDP, TCP или HTTP-туннель, задать абсолютное положение PTZ, искать события в архиве и работать с MQTT, обратным WSS и WebRTC с H.264. Для MPEG-4 Part 2 в Diagnostics нужен FFmpeg.

[SDK](../coverage.md) · [RTSP](../playback.md) · [WSS / WebRTC](../uplink.md) · [API](../../example_test.go) · [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) · [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC)

### [ONVIF + RTSP · 127.0.0.1](../virtual.md)

Запустите тесты из корня репозитория. Вторая команда поднимает виртуальную камеру на минуту. В другом терминале запустите интерфейс, вставьте выведенный SOAP-адрес в **Open**, оставьте логин пустым. Если порт занят, добавьте `-addr 127.0.0.1:8788`.

```sh
go test -count=1 -run '^Example|^TestLoopbackCamera$' . ./virtual
ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual
```

```sh
(cd tools/ui && go run . -saved "")
```

### v0.5.0

Интерфейс Diagnostics сравнивает возможности камер, экспортирует только счётчики и признаки, показывает архив и позволяет изменять параметры изображения для нескольких профилей после подтверждения. Звук AAC-LC включается отдельно. Используйте `-saved ""`, чтобы не сохранять пароль.

Если GetProfiles в Media2 возвращает ErrActionNotSupported, клиент пробует Media. После успешного Connect кэш очищается.

[Примеры SDK и границы поддержки T/G/M](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## Быстрый старт

### Запуск программы

Скачайте архив для своей системы со страницы [Releases](https://github.com/deepch/onvif/releases), распакуйте и запустите.

```
./onvif-ui -saved ""
http://127.0.0.1:8787
```

Откройте напечатанный адрес. Введите логин камеры, нажмите **Search** и выберите камеру. Чтобы открыть камеру по адресу, введите его, например `127.0.0.1:8080`, и нажмите **Open**. Программа слушает только loopback. `-addr` выбирает другой порт loopback. Ctrl+C останавливает её.

В macOS скачанный файл может попасть в карантин. `xattr -d com.apple.quarantine onvif-ui` снимает карантин.

### Запуск из исходников

Go 1.26.0 или новее.

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run . -saved ""
```

Статический бинарный файл:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## Установка

```
go get github.com/deepch/onvif@v0.7.0
```

## Сессия

`Open` сохраняет endpoint устройства и не устанавливает соединение. `Connect` аутентифицируется, когда устройство этого просит, затем привязывает адреса сервисов из `GetServices`. Пустые учётные данные остаются анонимными.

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

`examples/connect` читает `-addr`, `-username` и `-password`, вызывает `Open` и `Connect` и печатает привязанные сервисы, кэшированные профили и один URI потока.

## Профили

`Profiles` получает список медиа один раз и кэширует его. Последующий вызов `Profiles` не отправляет `GetProfiles`. `RefreshProfiles` получает список снова. `Stream` запрашивает `GetStreamUri` для профиля, который у вызывающего уже есть.

Media2 (`http://www.onvif.org/ver20/media/wsdl`) используется, когда это пространство имён привязано. Иначе фасад использует Media (`http://www.onvif.org/ver10/media/wsdl`). Токен остаётся на сервисе, который его выдал.

## Обнаружение

`Discover.Probe` — публичный вызов обнаружения. Он использует пакетное соединение, которое предоставляет вызывающий. Обход подсети остаётся выключенным, пока вызывающий его не включит.

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` — этот вызов. Он не привязывает UDP 3702.

## События

События — это явный pull-point: создать, вытянуть, продлить и отписаться. `Connect` не подписывается.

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

`examples/events` выполняет эту последовательность на подключённой сессии.

## tools/ui

[`tools/ui`](../../tools/ui) — локальная программа для Windows, Linux и Mac. Это отдельный модуль. Это не пример.
