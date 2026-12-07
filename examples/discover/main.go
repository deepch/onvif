// Command discover probes for ONVIF devices.
//
// Probe uses the packet connection this program opens. The program binds
// an ephemeral UDP port and does not bind port 3702. Building the package
// does not bind a port. The subnet sweep stays off.
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/deepch/onvif"
)

func main() {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		fatal(err)
	}
	defer conn.Close()

	devices, err := onvif.Discover{}.Probe(context.Background(), conn, onvif.DiscoverOptions{})
	if err != nil {
		fatal(err)
	}
	fmt.Printf("devices %d\n", len(devices))
	for _, dev := range devices {
		fmt.Printf("%s %s\n", dev.Endpoint, strings.Join(dev.XAddrs, " "))
	}
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "discover: %v\n", err)
	os.Exit(1)
}
