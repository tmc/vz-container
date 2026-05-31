//go:build linux

package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4/nclient4"
)

// startDHCPWhenAvailable starts DHCP once ifaceName exists.
func startDHCPWhenAvailable(ifaceName string) {
	go func() {
		const attempts = 40
		const delay = 250 * time.Millisecond

		for i := 0; i < attempts; i++ {
			if _, err := net.InterfaceByName(ifaceName); err == nil {
				startDHCP(ifaceName)
				return
			}
			time.Sleep(delay)
		}
		log.Printf("vminitd: no %s interface found; skipping DHCP", ifaceName)
	}()
}

// startDHCP starts DHCP on the specified interface in the background.
func startDHCP(ifaceName string) {
	go func() {
		log.Printf("vminitd: starting DHCP on %s...", ifaceName)

		// Retry loop
		for {
			if err := runDHCP(ifaceName); err != nil {
				log.Printf("vminitd: DHCP failed: %v", err)
				time.Sleep(5 * time.Second)
				continue
			}
			// Success
			break
		}
	}()
}

func runDHCP(ifaceName string) error {
	// Ensure interface is up
	if err := LinkSetUp(ifaceName); err != nil {
		return fmt.Errorf("link setup: %w", err)
	}

	// Create client
	client, err := nclient4.New(ifaceName)
	if err != nil {
		return fmt.Errorf("create dhcp client: %w", err)
	}

	// Request lease
	// Use a reasonable timeout
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	lease, err := client.Request(ctx)
	if err != nil {
		return fmt.Errorf("request lease: %w", err)
	}

	log.Printf("vminitd: DHCP success: IP=%v, Router=%v", lease.ACK.YourIPAddr, lease.ACK.Router())

	// Configure interface
	// 1. IP
	mask := lease.ACK.SubnetMask()
	ones, _ := mask.Size()
	cidr := fmt.Sprintf("%s/%d", lease.ACK.YourIPAddr, ones)

	if err := AddrAdd(ifaceName, cidr); err != nil {
		return fmt.Errorf("add ip %s: %w", cidr, err)
	}

	// 2. Default Gateway
	routers := lease.ACK.Router()
	if len(routers) > 0 {
		gw := routers[0]
		if err := RouteAddDefault(ifaceName, gw.String()); err != nil {
			// Ignore if exists?
			log.Printf("vminitd: add default route %s: %v", gw, err)
		}
	}

	// 3. DNS
	dns := lease.ACK.DNS()
	var nameservers []string
	for _, d := range dns {
		nameservers = append(nameservers, d.String())
	}
	if len(nameservers) > 0 {
		configureDNS(nameservers)
	}

	return nil
}
