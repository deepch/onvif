# onvif

[English](../../README.md) | **简体中文** | [हिन्दी](../hi/README.md) | [Español](../es/README.md) | [Français](../fr/README.md) | [العربية](../ar/README.md) | [বাংলা](../bn/README.md) | [Português (Brasil)](../pt/README.md) | [Русский](../ru/README.md) | [اردو](../ur/README.md)

一个 Go 语言的 ONVIF 客户端，附带一个小型本地程序：查找摄像机、在浏览器中播放实时画面、控制 PTZ，并打开摄像机报告的每个服务。

<p align="center">
  <img src="../../doc/img/devices.png" alt="onvif-ui 找到了 10.0.0.20 上的摄像机 Lobby，设备列表中显示其静态画面，实时画面正在播放" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="实时画面上的方形 PTZ 按钮、变焦按钮以及 Door 和 Gate 预置位" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="已打开的 Media2 部分，显示 Main 配置文件的视频编码器和 GetProfiles 数据" width="48%">
</p>

截图展示的是一台假摄像机：Lobby，地址 10.0.0.20，由用户 operator 打开。画面是生成的测试图案。

`github.com/deepch/onvif` 是一个用于 Go 的 ONVIF 客户端。它需要 Go 1.26.0。许可证是 MIT。

生成的绑定覆盖 ONVIF 26.06 WSDL 集合：614 个服务操作加上 13 个通知操作，并配有手写的运行时。Profile 符合性是该表面的一部分。

## v0.5.0

在 Diagnostics 中可以比较摄像机功能、仅导出计数和功能标志、浏览录像，并在确认后批量修改图像设置。可手动启用 AAC-LC 音频。使用 `-saved ""` 可禁止保存密码。

当 Media2 的 GetProfiles 返回 ErrActionNotSupported 时，客户端会尝试 Media。Connect 成功后会清空缓存。

[SDK 示例与 T/G/M 支持范围](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## 快速开始

### 运行程序

从 [Releases](https://github.com/deepch/onvif/releases) 下载适合你系统的压缩包，解压后运行。

```
./onvif-ui
http://127.0.0.1:8787
```

打开打印出的地址。输入摄像机登录信息，按 **Search**，然后选择一台摄像机。要按地址打开摄像机，请输入地址，例如 `10.0.0.20`，然后按 **Open**。程序只监听回环地址。`-addr` 可选择另一个回环端口。Ctrl+C 停止程序。

在 macOS 上，下载的二进制文件可能被隔离。`xattr -d com.apple.quarantine onvif-ui` 可解除隔离。

### 从源码运行

需要 Go 1.26.0 或更新版本。

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run .
```

静态二进制文件：

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## 安装

```
go get github.com/deepch/onvif@v0.5.0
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
defer session.Close()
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
