# onvif

`github.com/deepch/onvif` عميل ONVIF للغة Go. يتطلب Go 1.26.0. الرخصة هي MIT.

تغطي الارتباطات المولَّدة مجموعة WSDL الخاصة بـ ONVIF 26.06: 614 عملية خدمة بالإضافة إلى 13 عملية إشعار، إلى جانب بيئة تشغيل مكتوبة يدويًا. مطابقة البروفايل هي شريحة من هذا السطح. التصميم في [ARCHITECTURE.md](../../ARCHITECTURE.md).

## التثبيت

```
go get github.com/deepch/onvif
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

[`tools/ui`](../../tools/ui) برنامج محلي لـ Windows وMac. هو وحدة منفصلة. ليس مثالًا.
