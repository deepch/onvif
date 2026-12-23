# onvif

[English](../../README.md) | [简体中文](../zh/README.md) | [हिन्दी](../hi/README.md) | [Español](../es/README.md) | [Français](../fr/README.md) | [العربية](../ar/README.md) | **বাংলা** | [Português (Brasil)](../pt/README.md) | [Русский](../ru/README.md) | [اردو](../ur/README.md)

Go-এর জন্য একটি ONVIF ক্লায়েন্ট, সঙ্গে একটি ছোট লোকাল প্রোগ্রাম যা ক্যামেরা খোঁজে, ব্রাউজারে লাইভ ছবি চালায়, PTZ নাড়ায়, এবং ক্যামেরা যে সব সার্ভিস জানায় তার প্রতিটি খোলে।

<p align="center">
  <img src="../../doc/img/devices.png" alt="onvif-ui 10.0.0.20-এ ক্যামেরা Lobby খুঁজে পেয়েছে, ডিভাইস তালিকায় তার স্থির ছবি, আর লাইভ ছবি চলছে" width="96%">
</p>
<p align="center">
  <img src="../../doc/img/live.png" alt="লাইভ ছবির উপর চৌকো PTZ বোতাম, জুম বোতাম, এবং Door ও Gate প্রিসেট" width="48%">
  &nbsp;
  <img src="../../doc/img/section.png" alt="খোলা Media2 সেকশন, Main প্রোফাইলের ভিডিও এনকোডার ও GetProfiles ডেটা সহ" width="48%">
</p>

স্ক্রিনশটগুলো একটি নকল ক্যামেরা দেখায়: Lobby, ঠিকানা 10.0.0.20, ব্যবহারকারী operator খুলেছেন। ছবিটি একটি তৈরি করা টেস্ট প্যাটার্ন।

`github.com/deepch/onvif` Go-এর জন্য একটি ONVIF ক্লায়েন্ট। এটি Go 1.26.0 প্রয়োজন। লাইসেন্স MIT।

তৈরি করা বাইন্ডিং ONVIF 26.06-এর WSDL সেট কভার করে: 614টি সার্ভিস অপারেশন এবং 13টি নোটিফিকেশন অপারেশন, সাথে হাতে লেখা একটি রানটাইম। প্রোফাইল সামঞ্জস্য এই পৃষ্ঠের একটি অংশ।

## v0.5.0

Diagnostics থেকে ক্যামেরার ক্ষমতা তুলনা করুন, শুধু সূচক ও সংখ্যা রপ্তানি করুন, রেকর্ডিংয়ের তালিকা দেখুন এবং নিশ্চিত করার পরে একাধিক প্রোফাইলের ছবির সেটিং বদলান। AAC-LC অডিও ঐচ্ছিক। পাসওয়ার্ড সংরক্ষণ বন্ধ করতে `-saved ""` ব্যবহার করুন।

Media2 এর GetProfiles থেকে ErrActionNotSupported এলে ক্লায়েন্ট Media চেষ্টা করে। Connect সফল হলে ক্যাশ খালি হয়।

[SDK উদাহরণ ও T/G/M সমর্থন](../coverage.md) · `Information` · `SnapshotForProfile` · `Move` · `Stop` · `WatchEvents` · `Recordings` · `ReplayURI` · `ParseMetadata`

## দ্রুত শুরু

### প্রোগ্রাম চালান

[Releases](https://github.com/deepch/onvif/releases) থেকে আপনার সিস্টেমের আর্কাইভ ডাউনলোড করুন, খুলুন, এবং চালান।

```
./onvif-ui
http://127.0.0.1:8787
```

ছাপা ঠিকানাটি খুলুন। ক্যামেরার লগইন দিন, **Search** চাপুন, এবং একটি ক্যামেরা বেছে নিন। ঠিকানা দিয়ে ক্যামেরা খুলতে ঠিকানা লিখুন, যেমন `10.0.0.20`, তারপর **Open** চাপুন। প্রোগ্রাম শুধু loopback-এ শোনে। `-addr` অন্য একটি loopback পোর্ট বেছে নেয়। Ctrl+C এটি থামায়।

macOS-এ ডাউনলোড করা বাইনারি quarantine-এ থাকতে পারে। `xattr -d com.apple.quarantine onvif-ui` তা সরায়।

### সোর্স থেকে চালান

Go 1.26.0 বা নতুন।

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run .
```

একটি স্ট্যাটিক বাইনারি:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

## ইনস্টল

```
go get github.com/deepch/onvif@v0.5.0
```

## সেশন

`Open` ডিভাইসের এন্ডপয়েন্ট রাখে এবং সংযোগ খোলে না। `Connect` ডিভাইস চাইলে পরিচয় যাচাই করে, তারপর `GetServices` থেকে সার্ভিসের ঠিকানা বাঁধে। খালি ক্রেডেনশিয়াল বেনামি থাকে।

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

`examples/connect` `-addr`, `-username` ও `-password` পড়ে, `Open` ও `Connect` কল করে, এবং বাঁধা সার্ভিস, ক্যাশ করা প্রোফাইল ও একটি স্ট্রিম URI ছাপে।

## প্রোফাইল

`Profiles` মিডিয়া তালিকা একবার আনে এবং ক্যাশ করে। পরের `Profiles` কল `GetProfiles` পাঠায় না। `RefreshProfiles` আবার আনে। `Stream` এমন একটি প্রোফাইলের জন্য `GetStreamUri` চায় যা কলকারীর কাছে আগে থেকেই আছে।

সেই নেমস্পেস বাঁধা থাকলে Media2 (`http://www.onvif.org/ver20/media/wsdl`) ব্যবহার হয়। নইলে ফ্যাসাড Media (`http://www.onvif.org/ver10/media/wsdl`) ব্যবহার করে। একটি টোকেন যে সার্ভিস দিয়েছে সেই সার্ভিসেই থাকে।

## আবিষ্কার

`Discover.Probe` হলো সর্বজনীন আবিষ্কারের কল। এটি কলকারীর দেওয়া একটি প্যাকেট সংযোগ ব্যবহার করে। সাবনেট সুইপ বন্ধ থাকে, যদি না কলকারী সেটি সেট করে।

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` সেই কল। এটি UDP 3702 বাঁধে না।

## ইভেন্ট

ইভেন্ট একটি স্পষ্ট পুল-পয়েন্ট: তৈরি, টানা, নবায়ন, গ্রাহকত্ব বাতিল। `Connect` সাবস্ক্রাইব করে না।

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

`examples/events` একটি সংযুক্ত সেশনে এই ক্রম চালায়।

## tools/ui

[`tools/ui`](../../tools/ui) Windows ও Mac-এর জন্য একটি স্থানীয় প্রোগ্রাম। এটি একটি আলাদা মডিউল। এটি একটি উদাহরণ নয়।
