package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

func TestMQTTExchange(t *testing.T) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	events := make(chan onvif.MQTTEvent, 2)
	done := make(chan error, 1)
	go func() {
		done <- watch(ctx, "tcp://"+l.Addr().String(), "gate", func(ev onvif.MQTTEvent) { events <- ev })
	}()
	l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	c, e := l.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, e = packets.ReadPacket(c); e != nil {
		t.Fatal(e)
	}
	if e = packets.NewControlPacket(packets.Connack).Write(c); e != nil {
		t.Fatal(e)
	}
	p, e := packets.ReadPacket(c)
	if e != nil {
		t.Fatal(e)
	}
	sub := p.(*packets.SubscribePacket)
	if sub.Topics[0] != "gate/onvif-ej/#" {
		t.Fatal(sub.Topics)
	}
	ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
	ack.MessageID = sub.MessageID
	ack.ReturnCodes = []byte{1}
	if e = ack.Write(c); e != nil {
		t.Fatal(e)
	}
	pub := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
	pub.TopicName = "gate/onvif-ej/RuleEngine/LineDetector/Crossed/&1"
	for _, body := range []string{"bad", `{"UtcTime":"2026-01-01T00:00:00Z","Source":{"Input":"1"},"Data":{"Count":42}}`} {
		pub.Payload = []byte(body)
		if e = pub.Write(c); e != nil {
			t.Fatal(e)
		}
	}
	select {
	case v := <-events:
		if string(v.Data["Count"]) != "42" {
			t.Fatal(v)
		}
	case <-ctx.Done():
		t.Fatal("missing publication")
	}
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
