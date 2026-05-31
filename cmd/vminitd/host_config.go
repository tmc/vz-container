package main

import (
	"fmt"
	"strings"

	pb "github.com/tmc/vz-container/proto"
)

func renderResolvConf(req *pb.ConfigureDnsRequest) string {
	var b strings.Builder
	for _, ns := range req.Nameservers {
		fmt.Fprintf(&b, "nameserver %s\n", ns)
	}
	if req.Domain != nil {
		fmt.Fprintf(&b, "domain %s\n", *req.Domain)
	}
	if len(req.SearchDomains) > 0 {
		fmt.Fprintf(&b, "search %s\n", strings.Join(req.SearchDomains, " "))
	}
	if len(req.Options) > 0 {
		fmt.Fprintf(&b, "options %s\n", strings.Join(req.Options, " "))
	}
	return b.String()
}

func renderHostsFile(req *pb.ConfigureHostsRequest) string {
	var lines []string
	if req.Comment != nil {
		lines = append(lines, "# "+*req.Comment)
	}
	for _, entry := range req.Entries {
		lines = append(lines, renderHostsEntry(entry))
	}
	return strings.Join(lines, "\n") + "\n"
}

func renderHostsEntry(entry *pb.ConfigureHostsRequest_HostsEntry) string {
	line := entry.IpAddress
	if len(entry.Hostnames) > 0 {
		line += " " + strings.Join(entry.Hostnames, " ")
	}
	if entry.Comment != nil {
		line += " # " + *entry.Comment + " "
	}
	return line
}
