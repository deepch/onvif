# onvif

`github.com/deepch/onvif` é um cliente ONVIF para Go. Ele requer Go 1.26.0. A licença é MIT.

Os bindings gerados cobrem o conjunto WSDL do ONVIF 26.06: 614 operações de serviço mais 13 operações de notificação, junto com um runtime escrito à mão. A conformidade de perfil é um recorte dessa superfície. O design está em [ARCHITECTURE.md](../../ARCHITECTURE.md).

## Instalação

```
go get github.com/deepch/onvif
```

## Sessão

`Open` armazena o endpoint do dispositivo e não disca. `Connect` autentica quando o dispositivo pede e, em seguida, vincula os endereços de serviço a partir de `GetServices`. Credenciais vazias permanecem anônimas.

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

`examples/connect` lê `-addr`, `-username` e `-password`, chama `Open` e `Connect` e imprime os serviços vinculados, os perfis em cache e um URI de stream.

## Perfis

`Profiles` busca a lista de mídia uma vez e a guarda em cache. Uma chamada posterior de `Profiles` não envia `GetProfiles`. `RefreshProfiles` busca de novo. `Stream` pede `GetStreamUri` para um perfil que o chamador já tem.

Media2 (`http://www.onvif.org/ver20/media/wsdl`) é usado quando esse namespace está vinculado. Caso contrário, a fachada usa Media (`http://www.onvif.org/ver10/media/wsdl`). Um token permanece no serviço que o emitiu.

## Descoberta

`Discover.Probe` é a chamada pública de descoberta. Ela usa uma conexão de pacotes que o chamador fornece. A varredura de sub-rede permanece desligada, a menos que o chamador a ligue.

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` é essa chamada. Ela não vincula o UDP 3702.

## Eventos

Os eventos são um pull-point explícito: criar, puxar, renovar e cancelar a inscrição. `Connect` não se inscreve.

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

`examples/events` executa essa sequência em uma sessão conectada.

## tools/ui

[`tools/ui`](../../tools/ui) é um programa local para Windows e Mac. É um módulo separado. Não é um exemplo.
