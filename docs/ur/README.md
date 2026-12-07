# onvif

`github.com/deepch/onvif` گو کے لیے ایک ONVIF کلائنٹ ہے۔ اس کے لیے Go 1.26.0 درکار ہے۔ لائسنس MIT ہے۔

تیار شدہ بائنڈنگز ONVIF 26.06 کے WSDL مجموعے کا احاطہ کرتی ہیں: 614 سروس آپریشنز کے علاوہ 13 اطلاعی آپریشنز، اور ان کے ساتھ ہاتھ سے لکھا ہوا رن ٹائم۔ پروفائل کی مطابقت اس سطح کا ایک حصّہ ہے۔ ڈیزائن [ARCHITECTURE.md](../../ARCHITECTURE.md) میں ہے۔

## تنصیب

```
go get github.com/deepch/onvif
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

[`tools/ui`](../../tools/ui) Windows اور Mac کے لیے ایک مقامی پروگرام ہے۔ یہ الگ ماڈیول ہے۔ یہ مثال نہیں ہے۔
