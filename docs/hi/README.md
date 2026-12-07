# onvif

`github.com/deepch/onvif` Go के लिए एक ONVIF क्लाइंट है। इसे Go 1.26.0 चाहिए। लाइसेंस MIT है।

जनरेट किए गए बाइंडिंग ONVIF 26.06 WSDL सेट को कवर करते हैं: 614 सेवा ऑपरेशन और 13 अधिसूचना ऑपरेशन, साथ ही एक हाथ से लिखा रनटाइम। Profile अनुरूपता उस सतह का एक टुकड़ा है। डिज़ाइन [ARCHITECTURE.md](../../ARCHITECTURE.md) में है।

## स्थापना

```
go get github.com/deepch/onvif
```

## सत्र

`Open` डिवाइस का एंडपॉइंट सहेजता है और डायल नहीं करता। `Connect` तब प्रमाणित करता है जब डिवाइस माँगे, फिर `GetServices` से सेवा पते बाँधता है। खाली क्रेडेंशियल अनाम रहते हैं।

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

`examples/connect` `-addr`, `-username` और `-password` पढ़ता है, `Open` और `Connect` को कॉल करता है, और बँधी सेवाएँ, कैश की गई प्रोफ़ाइलें और एक स्ट्रीम URI छापता है।

## प्रोफ़ाइलें

`Profiles` मीडिया सूची एक बार लाता है और उसे कैश करता है। बाद की `Profiles` कॉल `GetProfiles` नहीं भेजती। `RefreshProfiles` फिर से लाता है। `Stream` उस प्रोफ़ाइल के लिए `GetStreamUri` माँगता है जो कॉल करने वाले के पास पहले से है।

Media2 (`http://www.onvif.org/ver20/media/wsdl`) तब उपयोग होता है जब वह नेमस्पेस बँधा हो। अन्यथा फ़साड Media (`http://www.onvif.org/ver10/media/wsdl`) का उपयोग करता है। टोकन उसी सेवा पर रहता है जिसने उसे जारी किया।

## खोज

`Discover.Probe` सार्वजनिक खोज कॉल है। यह उस पैकेट कनेक्शन का उपयोग करता है जो कॉल करने वाला देता है। सबनेट स्वीप तब तक बंद रहता है जब तक कॉल करने वाला उसे सेट न करे।

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` वही कॉल है। यह UDP 3702 को बाइंड नहीं करता।

## घटनाएँ

घटनाएँ एक स्पष्ट पुल-पॉइंट हैं: बनाना, खींचना, नवीनीकरण, सदस्यता रद्द करना। `Connect` सदस्यता नहीं लेता।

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

`examples/events` उस क्रम को एक जुड़े सत्र पर चलाता है।

## tools/ui

[`tools/ui`](../../tools/ui) Windows और Mac के लिए एक स्थानीय प्रोग्राम है। यह एक अलग मॉड्यूल है। यह उदाहरण नहीं है।
