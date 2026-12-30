# onvif

[English](../../README.md) · [Русский](../ru/README.md) · [简体中文](../zh/README.md) · [Español](../es/README.md) · [Português (Brasil)](../pt/README.md) · [Deutsch](../de/README.md) · [Français](../fr/README.md) · **हिन्दी** · [العربية](../ar/README.md) · [বাংলা](../bn/README.md) · [اردو](../ur/README.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](../../go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/onvif.svg)](https://pkg.go.dev/github.com/deepch/onvif)
[v0.7.0](https://github.com/deepch/onvif/releases/tag/v0.7.0) · [MIT](../../LICENSE)

Go के लिए एक ONVIF क्लाइंट, साथ में एक छोटा लोकल प्रोग्राम जो कैमरे खोजता है, ब्राउज़र में लाइव तस्वीर चलाता है, PTZ घुमाता है, और कैमरे की बताई हर सेवा खोलता है।

<p align="center">
  <img src="../../doc/img/devices.png" alt="स्थानीय वर्चुअल कैमरा, फ़ोटो, वीडियो और गति की घटनाएँ" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="लाइव H.264 वीडियो" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="Media2 सेवा" width="48%">
</p>

Observatory एक स्थानीय वर्चुअल कैमरा है जो कंप्यूटर से बनाया गया दृश्य दिखाता है।

`github.com/deepch/onvif` Go के लिए एक ONVIF क्लाइंट है। इसे Go 1.26.0 चाहिए। लाइसेंस MIT है।

जनरेट किए गए बाइंडिंग ONVIF 26.06 WSDL सेट को कवर करते हैं: 614 सेवा ऑपरेशन और 13 अधिसूचना ऑपरेशन, साथ ही एक हाथ से लिखा रनटाइम। Profile अनुरूपता उस सतह का एक टुकड़ा है।

## v0.7.0

v0.7.0 में UDP, TCP, HTTP टनल, PTZ की निश्चित स्थिति, रिकॉर्ड किए गए इवेंट की खोज, MQTT, WSS और WebRTC (H.264) उपलब्ध हैं।

[SDK](../coverage.md) · [RTSP](../playback.md) · [WSS / WebRTC](../uplink.md) · [API](../../example_test.go) · [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) · [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC)

### [ONVIF + RTSP · 127.0.0.1](../virtual.md)

रिपॉज़िटरी की मूल निर्देशिका से परीक्षण चलाएँ। दूसरी कमांड एक मिनट के लिए वर्चुअल कैमरा शुरू करती है। दूसरे टर्मिनल में इंटरफ़ेस चलाएँ और बिना लॉगिन के **Open** में SOAP पता डालें।

```sh
go test -count=1 -run '^Example|^TestLoopbackCamera$' . ./virtual
ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual
```

```sh
(cd tools/ui && go run . -saved "")
```

### v0.5.0

Diagnostics में कैमरों की क्षमताओं की तुलना करें, केवल संकेतक और संख्याएँ निर्यात करें, रिकॉर्डिंग देखें और पुष्टि के बाद कई प्रोफ़ाइलों की छवि सेटिंग बदलें। AAC-LC ऑडियो वैकल्पिक है। पासवर्ड सहेजना बंद करने के लिए `-saved ""` का उपयोग करें।

यदि Media2 का GetProfiles, ErrActionNotSupported लौटाता है तो क्लाइंट Media आज़माता है। सफल Connect के बाद कैश साफ़ होता है।

[SDK के उदाहरण और T/G/M समर्थन](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## त्वरित शुरुआत

### प्रोग्राम चलाएँ

[Releases](https://github.com/deepch/onvif/releases) से अपने सिस्टम का आर्काइव डाउनलोड करें, उसे खोलें, और चलाएँ।

```
./onvif-ui -saved ""
http://127.0.0.1:8787
```

छपा हुआ पता खोलें। कैमरे का लॉगिन भरें, **Search** दबाएँ, और एक कैमरा चुनें। पते से कैमरा खोलने के लिए पता लिखें, जैसे `127.0.0.1:8080`, और **Open** दबाएँ। प्रोग्राम केवल loopback पर सुनता है। `-addr` दूसरा loopback पोर्ट चुनता है। Ctrl+C इसे रोकता है।

macOS पर डाउनलोड की गई बाइनरी quarantine में हो सकती है। `xattr -d com.apple.quarantine onvif-ui` इसे हटाता है।

### सोर्स से चलाएँ

Go 1.26.0 या नया।

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run . -saved ""
```

एक स्टैटिक बाइनरी:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## स्थापना

```
go get github.com/deepch/onvif@v0.7.0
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
defer session.Close()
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

[`tools/ui`](../../tools/ui) Windows, Linux और Mac के लिए एक स्थानीय प्रोग्राम है। यह एक अलग मॉड्यूल है। यह उदाहरण नहीं है।
