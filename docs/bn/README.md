# onvif

`github.com/deepch/onvif` Go-এর জন্য একটি ONVIF ক্লায়েন্ট। এটি Go 1.26.0 প্রয়োজন। লাইসেন্স MIT।

তৈরি করা বাইন্ডিং ONVIF 26.06-এর WSDL সেট কভার করে: 614টি সার্ভিস অপারেশন এবং 13টি নোটিফিকেশন অপারেশন, সাথে হাতে লেখা একটি রানটাইম। প্রোফাইল সামঞ্জস্য এই পৃষ্ঠের একটি অংশ। নকশা আছে [ARCHITECTURE.md](../../ARCHITECTURE.md)-এ।

## ইনস্টল

```
go get github.com/deepch/onvif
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
