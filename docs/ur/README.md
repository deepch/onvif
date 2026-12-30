# onvif

[English](../../README.md) · [Русский](../ru/README.md) · [简体中文](../zh/README.md) · [Español](../es/README.md) · [Português (Brasil)](../pt/README.md) · [Deutsch](../de/README.md) · [Français](../fr/README.md) · [हिन्दी](../hi/README.md) · [العربية](../ar/README.md) · [বাংলা](../bn/README.md) · **اردو**

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](../../go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/onvif.svg)](https://pkg.go.dev/github.com/deepch/onvif)
[v0.7.0](https://github.com/deepch/onvif/releases/tag/v0.7.0) · [MIT](../../LICENSE)

Go کے لیے ایک ONVIF کلائنٹ، ساتھ میں ایک چھوٹا مقامی پروگرام جو کیمرے تلاش کرتا ہے، براؤزر میں براہِ راست تصویر چلاتا ہے، PTZ ہلاتا ہے، اور کیمرے کی بتائی ہوئی ہر سروس کھولتا ہے۔

<p align="center">
  <img src="../../doc/img/devices.png" alt="مقامی ورچوئل کیمرے کی تصویر، ویڈیو اور حرکت کے واقعات" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="براہ راست H.264 ویڈیو" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="Media2 سروس" width="48%">
</p>

Observatory ایک مقامی ورچوئل کیمرا ہے جس میں کمپیوٹر سے بنایا گیا منظر دکھائی دیتا ہے۔

`github.com/deepch/onvif` گو کے لیے ایک ONVIF کلائنٹ ہے۔ اس کے لیے Go 1.26.0 درکار ہے۔ لائسنس MIT ہے۔

تیار شدہ بائنڈنگز ONVIF 26.06 کے WSDL مجموعے کا احاطہ کرتی ہیں: 614 سروس آپریشنز کے علاوہ 13 اطلاعی آپریشنز، اور ان کے ساتھ ہاتھ سے لکھا ہوا رن ٹائم۔ پروفائل کی مطابقت اس سطح کا ایک حصّہ ہے۔

## v0.7.0

نسخہ v0.7.0 میں UDP، TCP، HTTP ٹنل، PTZ کی مقررہ پوزیشن، محفوظ واقعات کی تلاش، MQTT، WSS اور WebRTC (H.264) دستیاب ہیں۔

[SDK](../coverage.md) · [RTSP](../playback.md) · [WSS / WebRTC](../uplink.md) · [API](../../example_test.go) · [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) · [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC)

### [ONVIF + RTSP · 127.0.0.1](../virtual.md)

ریپوزٹری کے مرکزی فولڈر سے ٹیسٹ چلائیں۔ دوسری کمانڈ ایک منٹ کے لیے ورچوئل کیمرا شروع کرتی ہے۔ دوسرے ٹرمینل میں انٹرفیس چلائیں اور لاگ ان کے بغیر **Open** میں SOAP پتہ درج کریں۔

```sh
go test -count=1 -run '^Example|^TestLoopbackCamera$' . ./virtual
ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual
```

```sh
(cd tools/ui && go run . -saved "")
```

### v0.5.0

Diagnostics میں کیمروں کی خصوصیات کا موازنہ کریں، صرف اعداد اور اشارے برآمد کریں، ریکارڈنگ کی فہرست دیکھیں اور تصدیق کے بعد متعدد پروفائلز کی تصویر کی ترتیبات بدلیں۔ AAC-LC آڈیو اختیاری ہے۔ پاس ورڈ محفوظ کرنے سے روکنے کے لیے `-saved ""` استعمال کریں۔

اگر Media2 کا GetProfiles جواب میں ErrActionNotSupported دے تو کلائنٹ Media آزماتا ہے۔ کامیاب Connect کے بعد کیش صاف ہو جاتا ہے۔

[SDK کی مثالیں اور T/G/M کی معاونت](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## فوری آغاز

### پروگرام چلائیں

[Releases](https://github.com/deepch/onvif/releases) سے اپنے سسٹم کا آرکائیو ڈاؤن لوڈ کریں، کھولیں، اور چلائیں۔

```
./onvif-ui -saved ""
http://127.0.0.1:8787
```

چھپا ہوا پتا کھولیں۔ کیمرے کا لاگ اِن درج کریں، **Search** دبائیں، اور ایک کیمرا چنیں۔ پتے سے کیمرا کھولنے کے لیے پتا لکھیں، مثلاً `127.0.0.1:8080`، اور **Open** دبائیں۔ پروگرام صرف loopback پر سنتا ہے۔ `-addr` دوسرا loopback پورٹ چنتا ہے۔ Ctrl+C اسے روکتا ہے۔

macOS پر ڈاؤن لوڈ کی گئی بائنری quarantine میں ہو سکتی ہے۔ `xattr -d com.apple.quarantine onvif-ui` اسے ہٹاتا ہے۔

### سورس سے چلائیں

Go 1.26.0 یا نیا۔

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run . -saved ""
```

ایک اسٹیٹک بائنری:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## تنصیب

```
go get github.com/deepch/onvif@v0.7.0
```

## سیشن

`Open` ڈیوائس کا اینڈ پوائنٹ محفوظ کرتا ہے اور ڈائل نہیں کرتا۔ `Connect` اس وقت تصدیقِ هویت کرتا ہے جب ڈیوائس مانگے، پھر `GetServices` سے سروس کے پتے باندھتا ہے۔ خالی اسناد گمنام رہتی ہیں۔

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

`examples/connect` `-addr`، `-username` اور `-password` پڑھتا ہے، `Open` اور `Connect` بلاتا ہے، اور بندھی سروسز، کیش شدہ پروفائلز اور ایک سٹریم URI چھاپتا ہے۔

## پروفائلز

`Profiles` میڈیا فہرست ایک بار لاتا ہے اور اسے کیش کرتا ہے۔ بعد والی `Profiles` کال `GetProfiles` نہیں بھیجتی۔ `RefreshProfiles` دوبارہ لاتا ہے۔ `Stream` ایسے پروفائل کے لیے `GetStreamUri` مانگتا ہے جو بلانے والے کے پاس پہلے سے ہو۔

Media2 (`http://www.onvif.org/ver20/media/wsdl`) اس وقت استعمال ہوتا ہے جب وہ نیم اسپیس بندھا ہو۔ ورنہ فیساڈ Media (`http://www.onvif.org/ver10/media/wsdl`) استعمال کرتا ہے۔ ٹوکن اسی سروس پر رہتا ہے جس نے اسے جاری کیا۔

## دریافت

`Discover.Probe` عوامی دریافت کی کال ہے۔ یہ پیکٹ کنکشن استعمال کرتا ہے جو بلانے والا دیتا ہے۔ سب نیٹ کی چھان بین بند رہتی ہے جب تک بلانے والا اسے چالو نہ کرے۔

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` یہی کال ہے۔ یہ UDP 3702 نہیں باندھتا۔

## واقعات

واقعات ایک واضح پل پوائنٹ ہیں: بنانا، کھینچنا، تجدید، رکنیت ختم کرنا۔ `Connect` رکنیت نہیں لیتا۔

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

`examples/events` ایک منسلک سیشن پر یہ ترتیب چلاتا ہے۔

## tools/ui

[`tools/ui`](../../tools/ui) Windows, Linux اور Mac کے لیے ایک مقامی پروگرام ہے۔ یہ الگ ماڈیول ہے۔ یہ مثال نہیں ہے۔
