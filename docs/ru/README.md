# onvif

`github.com/deepch/onvif` — клиент ONVIF для Go. Требуется Go 1.26.0. Лицензия — MIT.

Сгенерированные привязки покрывают набор WSDL ONVIF 26.06: 614 операций сервисов плюс 13 операций уведомлений, вместе с runtime, написанным вручную. Соответствие профилю — срез этой поверхности. Дизайн описан в [ARCHITECTURE.md](../../ARCHITECTURE.md).

## Установка

```
go get github.com/deepch/onvif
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

[`tools/ui`](../../tools/ui) — локальная программа для Windows и Mac. Это отдельный модуль. Это не пример.
