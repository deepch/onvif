# onvif

[English](../../README.md) · [Русский](../ru/README.md) · [简体中文](../zh/README.md) · [Español](../es/README.md) · [Português (Brasil)](../pt/README.md) · [Deutsch](../de/README.md) · [Français](../fr/README.md) · [हिन्दी](../hi/README.md) · **العربية** · [বাংলা](../bn/README.md) · [اردو](../ur/README.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](../../go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/onvif.svg)](https://pkg.go.dev/github.com/deepch/onvif)
[v0.7.0](https://github.com/deepch/onvif/releases/tag/v0.7.0) · [MIT](../../LICENSE)

عميل ONVIF للغة Go، مع برنامج محلي صغير يعثر على الكاميرات، ويعرض الصورة الحية في المتصفح، ويحرّك PTZ، ويفتح كل خدمة تعلنها الكاميرا.

<p align="center">
  <img src="../../doc/img/devices.png" alt="كاميرا محلية افتراضية تعرض صورة وفيديو وأحداث حركة" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="بث H.264 مباشر" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="خدمة Media2" width="48%">
</p>

تعرض الكاميرا المحلية الافتراضية Observatory منظراً طبيعياً مولّداً بالحاسوب.

`github.com/deepch/onvif` عميل ONVIF للغة Go. يتطلب Go 1.26.0. الرخصة هي MIT.

تغطي الارتباطات المولَّدة مجموعة WSDL الخاصة بـ ONVIF 26.06: 614 عملية خدمة بالإضافة إلى 13 عملية إشعار، إلى جانب بيئة تشغيل مكتوبة يدويًا. مطابقة البروفايل هي شريحة من هذا السطح.

## v0.7.0

يدعم الإصدار v0.7.0 اختيار UDP أو TCP أو نفق HTTP وتحديد موضع PTZ المطلق والبحث في الأحداث المسجلة ويدعم MQTT وWSS وWebRTC مع H.264.

[SDK](../coverage.md) · [RTSP](../playback.md) · [WSS / WebRTC](../uplink.md) · [API](../../example_test.go) · [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) · [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC)

### [ONVIF + RTSP · 127.0.0.1](../virtual.md)

شغّل الاختبارات من جذر المستودع. يشغّل الأمر الثاني كاميرا افتراضية لمدة دقيقة. شغّل الواجهة في طرفية أخرى وأدخل عنوان SOAP المعروض في **Open** دون بيانات دخول.

```sh
go test -count=1 -run '^Example|^TestLoopbackCamera$' . ./virtual
ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual
```

```sh
(cd tools/ui && go run . -saved "")
```

### v0.5.0

تتيح لوحة Diagnostics مقارنة إمكانات الكاميرات وتصدير المؤشرات والأعداد فقط وعرض قائمة التسجيلات وتعديل إعدادات الصورة لعدة ملفات تعريف بعد التأكيد. صوت AAC-LC اختياري. استخدم `-saved ""` لتعطيل حفظ كلمة المرور.

إذا أعاد GetProfiles في Media2 الخطأ ErrActionNotSupported يحاول العميل استخدام Media. يمسح Connect ذاكرة التخزين المؤقت عند النجاح.

[أمثلة SDK ونطاق دعم T/G/M](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## البدء السريع

### تشغيل البرنامج

نزّل الأرشيف الخاص بنظامك من [Releases](https://github.com/deepch/onvif/releases)، وفك ضغطه، ثم شغّله.

```
./onvif-ui -saved ""
http://127.0.0.1:8787
```

افتح العنوان المطبوع. أدخل بيانات دخول الكاميرا، واضغط **Search**، واختر كاميرا. لفتح كاميرا بعنوانها، اكتب العنوان، مثل `127.0.0.1:8080`، واضغط **Open**. يستمع البرنامج على loopback فقط. يختار `-addr` منفذ loopback آخر. يوقفه Ctrl+C.

على macOS قد يُعزل الملف التنفيذي المنزَّل. يزيل `xattr -d com.apple.quarantine onvif-ui` هذا العزل.

### التشغيل من المصدر

Go 1.26.0 أو أحدث.

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run . -saved ""
```

ملف تنفيذي ثابت:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## التثبيت

```
go get github.com/deepch/onvif@v0.7.0
```

## الجلسة

`Open` يخزّن نقطة نهاية الجهاز ولا يفتح اتصالًا. `Connect` يصادق عندما يطلب الجهاز ذلك، ثم يربط عناوين الخدمات من `GetServices`. تبقى بيانات الاعتماد الفارغة مجهولة.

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

`examples/connect` يقرأ `-addr` و`-username` و`-password`، ويستدعي `Open` و`Connect`، ويطبع الخدمات المربوطة والملفات الشخصية المخزّنة مؤقتًا ومعرّف URI واحدًا للبث.

## الملفات الشخصية

`Profiles` يجلب قائمة الوسائط مرة واحدة ويخزّنها مؤقتًا. لا يرسل استدعاء لاحق لـ `Profiles` عملية `GetProfiles`. `RefreshProfiles` يجلب القائمة من جديد. `Stream` يطلب `GetStreamUri` لملف شخصي لدى المستدعي مسبقًا.

يُستخدم Media2 (`http://www.onvif.org/ver20/media/wsdl`) عندما يكون فضاء الأسماء هذا مربوطًا. وإلا فالواجهة تستخدم Media (`http://www.onvif.org/ver10/media/wsdl`). يبقى الرمز على الخدمة التي أصدرته.

## الاكتشاف

`Discover.Probe` هو استدعاء الاكتشاف العام. يستخدم اتصال حزم يوفّره المستدعي. يبقى مسح الشبكة الفرعية متوقفًا ما لم يفعّله المستدعي.

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` هو هذا الاستدعاء. لا يربط UDP 3702.

## الأحداث

الأحداث نقطة سحب صريحة: إنشاء، سحب، تجديد، إلغاء الاشتراك. `Connect` لا يشترك.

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

`examples/events` يشغّل هذا التسلسل على جلسة متصلة.

## tools/ui

[`tools/ui`](../../tools/ui) برنامج محلي لـ Windows, Linux وMac. هو وحدة منفصلة. ليس مثالًا.
