package main

import (
	"testing"

	pb "github.com/tmc/vz-container/proto"
)

func TestRenderResolvConf(t *testing.T) {
	domain := "example.test"
	got := renderResolvConf(&pb.ConfigureDnsRequest{
		Nameservers:   []string{"1.1.1.1", "2606:4700:4700::1111"},
		Domain:        &domain,
		SearchDomains: []string{"svc.local", "cluster.local"},
		Options:       []string{"ndots:5", "timeout:2"},
	})
	want := "" +
		"nameserver 1.1.1.1\n" +
		"nameserver 2606:4700:4700::1111\n" +
		"domain example.test\n" +
		"search svc.local cluster.local\n" +
		"options ndots:5 timeout:2\n"
	if got != want {
		t.Fatalf("renderResolvConf = %q, want %q", got, want)
	}
}

func TestRenderHostsFile(t *testing.T) {
	comment := "vz-container"
	entryComment := "primary"
	got := renderHostsFile(&pb.ConfigureHostsRequest{
		Comment: &comment,
		Entries: []*pb.ConfigureHostsRequest_HostsEntry{
			{
				IpAddress: "127.0.0.1",
				Hostnames: []string{"localhost"},
			},
			{
				IpAddress: "127.0.1.1",
				Hostnames: []string{"box", "box.local"},
				Comment:   &entryComment,
			},
		},
	})
	want := "" +
		"# vz-container\n" +
		"127.0.0.1 localhost\n" +
		"127.0.1.1 box box.local # primary \n"
	if got != want {
		t.Fatalf("renderHostsFile = %q, want %q", got, want)
	}
}

func TestRenderHostsFileEmpty(t *testing.T) {
	if got := renderHostsFile(&pb.ConfigureHostsRequest{}); got != "\n" {
		t.Fatalf("renderHostsFile empty = %q, want newline", got)
	}
}
