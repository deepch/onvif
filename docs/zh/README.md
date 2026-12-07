# onvif

`github.com/deepch/onvif` 是一个用于 Go 的 ONVIF 客户端。它需要 Go 1.26.0。许可证是 MIT。

生成的绑定覆盖 ONVIF 26.06 WSDL 集合：614 个服务操作加上 13 个通知操作，并配有手写的运行时。Profile 符合性是该表面的一部分。设计见 [ARCHITECTURE.md](../../ARCHITECTURE.md)。

## 安装

```
go get github.com/deepch/onvif
```

## 会话

`Open` 保存设备端点，并不拨号。`Connect` 在设备要求时进行认证，然后绑定来自 `GetServices` 的服务地址。空凭据保持匿名。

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

`examples/connect` 读取 `-addr`、`-username` 和 `-password`，调用 `Open` 和 `Connect`，并打印已绑定的服务、缓存的配置文件和一个流 URI。

## 配置文件

`Profiles` 获取一次媒体列表并缓存。之后的 `Profiles` 调用不会发送 `GetProfiles`。`RefreshProfiles` 再次获取。`Stream` 为调用方已有的配置文件请求 `GetStreamUri`。

Media2（`http://www.onvif.org/ver20/media/wsdl`）在该命名空间已绑定时使用。否则外观使用 Media（`http://www.onvif.org/ver10/media/wsdl`）。令牌留在签发它的服务上。

## 发现

`Discover.Probe` 是公开的发现调用。它使用调用方提供的数据包连接。子网扫描保持关闭，除非调用方设置它。

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` 就是这一调用。它不绑定 UDP 3702。

## 事件

事件是显式的拉取点：创建、拉取、续订、取消订阅。`Connect` 不会订阅。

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

`examples/events` 在已连接的会话上运行该序列。

## tools/ui

[`tools/ui`](../../tools/ui) 是用于 Windows 和 Mac 的本地程序。它是一个独立模块。它不是示例。
