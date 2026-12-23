# onvif

[English](../../README.md) | [简体中文](../zh/README.md) | [हिन्दी](../hi/README.md) | [Español](../es/README.md) | [Français](../fr/README.md) | [العربية](../ar/README.md) | [বাংলা](../bn/README.md) | **Português (Brasil)** | [Русский](../ru/README.md) | [اردو](../ur/README.md)

Um cliente ONVIF para Go, com um pequeno programa local que encontra câmeras, reproduz a imagem ao vivo no navegador, move o PTZ e abre cada serviço que a câmera informa.

<p align="center">
  <img src="../../doc/img/devices.png" alt="onvif-ui com a câmera Lobby encontrada em 10.0.0.20, sua imagem estática na lista de dispositivos e a imagem ao vivo em reprodução" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="Imagem ao vivo com o controle PTZ de botões quadrados, os botões de zoom e os presets Door e Gate" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="A seção Media2 aberta, com o codificador de vídeo e os dados de GetProfiles do perfil Main" width="48%">
</p>

As capturas mostram uma câmera falsa, Lobby em 10.0.0.20, aberta pelo usuário operator. A imagem é um padrão de teste gerado.

`github.com/deepch/onvif` é um cliente ONVIF para Go. Ele requer Go 1.26.0. A licença é MIT.

Os bindings gerados cobrem o conjunto WSDL do ONVIF 26.06: 614 operações de serviço mais 13 operações de notificação, junto com um runtime escrito à mão. A conformidade de perfil é um recorte dessa superfície.

## v0.5.0

Diagnostics compara recursos das câmeras, exporta somente indicadores e contagens, lista gravações e ajusta a imagem de vários perfis após confirmação. O áudio AAC-LC é opcional. Use `-saved ""` para não salvar a senha.

Se GetProfiles do Media2 retornar ErrActionNotSupported, o cliente tenta Media. Connect limpa o cache em caso de sucesso.

[Exemplos do SDK e cobertura T/G/M](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## Início rápido

### Executar o programa

Baixe o arquivo do seu sistema em [Releases](https://github.com/deepch/onvif/releases), descompacte e execute.

```
./onvif-ui
http://127.0.0.1:8787
```

Abra o endereço impresso. Informe o login da câmera, pressione **Search** e escolha uma câmera. Para abrir uma câmera pelo endereço, digite-o, por exemplo `10.0.0.20`, e pressione **Open**. O programa escuta apenas em loopback. `-addr` escolhe outra porta de loopback. Ctrl+C o encerra.

No macOS, um binário baixado pode ficar em quarentena. `xattr -d com.apple.quarantine onvif-ui` a remove.

### Executar a partir do código-fonte

Go 1.26.0 ou mais recente.

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run .
```

Um binário estático:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## Instalação

```
go get github.com/deepch/onvif@v0.5.0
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
defer session.Close()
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
