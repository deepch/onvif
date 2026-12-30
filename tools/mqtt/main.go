// Command mqtt subscribes to ONVIF JSON events using an independent broker connection.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/deepch/onvif"
	mqtt "github.com/eclipse/paho.mqtt.golang"
)

func watch(ctx context.Context, address, prefix string, handle func(onvif.MQTTEvent)) error {
	u, e := url.Parse(address)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "ssl" && u.Scheme != "wss" && u.Scheme != "tcp" && u.Scheme != "ws") || strings.ContainsAny(prefix, "+#\x00") {
		return errors.New("invalid MQTT broker or topic prefix")
	}
	opts := mqtt.NewClientOptions().AddBroker(address).SetClientID("onvif-" + rand.Text()[:16]).SetAutoReconnect(false).SetConnectTimeout(5 * time.Second)
	if u.Scheme == "ssl" || u.Scheme == "wss" {
		opts.SetUsername(os.Getenv("MQTT_USERNAME")).SetPassword(os.Getenv("MQTT_PASSWORD"))
	}
	lost := make(chan error, 1)
	opts.SetConnectionLostHandler(func(_ mqtt.Client, e error) { lost <- e })
	c := mqtt.NewClient(opts)
	token := c.Connect()
	if !token.WaitTimeout(6 * time.Second) {
		return errors.New("MQTT connect timeout")
	}
	if token.Error() != nil {
		return token.Error()
	}
	defer c.Disconnect(100)
	topic := "onvif-ej/#"
	if prefix != "" {
		topic = strings.TrimSuffix(prefix, "/") + "/" + topic
	}
	sub := c.Subscribe(topic, 1, func(_ mqtt.Client, m mqtt.Message) {
		if ev, e := onvif.ParseMQTTEvent(m.Topic(), m.Payload()); e == nil {
			handle(ev)
		}
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case e := <-lost:
		return e
	case <-time.After(5 * time.Second):
		return errors.New("MQTT subscribe timeout")
	case <-sub.Done():
		if sub.Error() != nil {
			return sub.Error()
		}
		if t, ok := sub.(*mqtt.SubscribeToken); ok && t.Result()[topic] == 0x80 {
			return errors.New("MQTT subscription denied")
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case e := <-lost:
		return e
	}
}
func main() {
	broker := flag.String("broker", "", "Paho broker URL, e.g. ssl://broker.example:8883")
	prefix := flag.String("prefix", "", "ONVIF camera topic prefix")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	e := watch(ctx, *broker, *prefix, func(v onvif.MQTTEvent) {
		fmt.Printf("%s %q (%d data items)\n", v.UtcTime.Format(time.RFC3339Nano), v.Topic, len(v.Data))
	})
	if e != nil && !errors.Is(e, context.Canceled) {
		fmt.Fprintln(os.Stderr, "MQTT connection or subscription failed")
		os.Exit(1)
	}
}
