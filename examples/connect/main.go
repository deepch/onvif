// Command connect opens one device session from flags.
//
// Open stores the endpoint and does not dial. Connect dials when this
// program runs. Building the package does not dial.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"

	"github.com/deepch/onvif"
)

func main() {
	addr := flag.String("addr", "", "device service URL")
	username := flag.String("username", "", "device username; empty with an empty password stays anonymous")
	password := flag.String("password", "", "device password")
	flag.Parse()

	if *addr == "" {
		fmt.Fprintln(os.Stderr, "connect: -addr is required")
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

	defer session.Close()
	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		fatal(err)
	}
	for _, svc := range session.Services() {
		fmt.Printf("%s %s\n", svc.Namespace, safeURL(svc.XAddr))
	}

	// Profiles fetches once and caches the list. A later call does not
	// send GetProfiles.
	profiles, err := session.Profiles(ctx)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("profiles %s\n", profiles.Service)
	for _, profile := range profiles.Profiles {
		fmt.Printf("%s %s %s\n", profile.Name, profile.Token, profile.Service)
	}
	if len(profiles.Profiles) == 0 {
		fmt.Fprintln(os.Stderr, "connect: no media profiles")
		os.Exit(1)
	}

	stream, err := session.Stream(ctx, profiles.Profiles[0])
	if err != nil {
		fatal(err)
	}
	fmt.Println(safeURL(stream.Uri))
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "connect: %v\n", err)
	os.Exit(1)
}

func safeURL(raw string) string {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" {
		return "[invalid URL]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}
