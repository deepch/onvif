// Command events opens a pull-point subscription on a connected session.
//
// Connect does not subscribe. Create, Pull, Renew, and Unsubscribe are
// explicit calls on the subscription.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/deepch/onvif"
)

const eventNamespace = "http://www.onvif.org/ver10/events/wsdl"

func main() {
	addr := flag.String("addr", "", "device service URL")
	username := flag.String("username", "", "device username; empty with an empty password stays anonymous")
	password := flag.String("password", "", "device password")
	flag.Parse()

	if *addr == "" {
		fmt.Fprintln(os.Stderr, "events: -addr is required")
		os.Exit(2)
	}

	session, err := onvif.Open(onvif.Config{
		Endpoint: *addr,
		Username: *username,
		Password: *password,
	})
	if err != nil {
		fatal(err)
	}

	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		fatal(err)
	}

	endpoint := eventEndpoint(session.Services())
	if endpoint == "" {
		fmt.Fprintln(os.Stderr, "events: event service is not bound")
		os.Exit(1)
	}

	sub, err := onvif.NewSubscription(session, onvif.SubscriptionConfig{
		Endpoint: endpoint,
	})
	if err != nil {
		fatal(err)
	}
	created, err := sub.Create(ctx)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("pull point %s\n", created.Address)

	pulled, err := sub.Pull(ctx)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("messages %d\n", len(pulled.Messages))

	if err := sub.Renew(ctx); err != nil {
		fatal(err)
	}
	if err := sub.Unsubscribe(ctx); err != nil {
		fatal(err)
	}
}

func eventEndpoint(services []onvif.Service) string {
	for _, svc := range services {
		if svc.Namespace == eventNamespace && svc.XAddr != "" {
			return svc.XAddr
		}
	}
	return ""
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "events: %v\n", err)
	os.Exit(1)
}
