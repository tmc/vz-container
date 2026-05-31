//go:build linux

package main

import (
	"fmt"
	"os"
	"strings"

	pb "github.com/tmc/vz-container/proto"
	"golang.org/x/sys/unix"
)

var guestMount = unix.Mount

type guestMountFlag struct {
	clear bool
	flag  uintptr
}

var guestMountFlags = map[string]guestMountFlag{
	"async":         {clear: true, flag: unix.MS_SYNCHRONOUS},
	"atime":         {clear: true, flag: unix.MS_NOATIME},
	"bind":          {flag: unix.MS_BIND},
	"defaults":      {},
	"dev":           {clear: true, flag: unix.MS_NODEV},
	"diratime":      {clear: true, flag: unix.MS_NODIRATIME},
	"dirsync":       {flag: unix.MS_DIRSYNC},
	"exec":          {clear: true, flag: unix.MS_NOEXEC},
	"mand":          {flag: unix.MS_MANDLOCK},
	"noatime":       {flag: unix.MS_NOATIME},
	"nodev":         {flag: unix.MS_NODEV},
	"nodiratime":    {flag: unix.MS_NODIRATIME},
	"noexec":        {flag: unix.MS_NOEXEC},
	"nomand":        {clear: true, flag: unix.MS_MANDLOCK},
	"norelatime":    {clear: true, flag: unix.MS_RELATIME},
	"nostrictatime": {clear: true, flag: unix.MS_STRICTATIME},
	"nosuid":        {flag: unix.MS_NOSUID},
	"rbind":         {flag: unix.MS_BIND | unix.MS_REC},
	"relatime":      {flag: unix.MS_RELATIME},
	"remount":       {flag: unix.MS_REMOUNT},
	"ro":            {flag: unix.MS_RDONLY},
	"rw":            {clear: true, flag: unix.MS_RDONLY},
	"strictatime":   {flag: unix.MS_STRICTATIME},
	"suid":          {clear: true, flag: unix.MS_NOSUID},
	"sync":          {flag: unix.MS_SYNCHRONOUS},
}

func mountGuest(req *pb.MountRequest) error {
	flags, data := parseGuestMountOptions(req.Options)
	if flags&unix.MS_BIND != 0 {
		return bindGuestMount(req.Source, req.Destination, flags, data)
	}
	if err := os.MkdirAll(req.Destination, 0755); err != nil {
		return fmt.Errorf("mkdir %s: %w", req.Destination, err)
	}
	if err := guestMount(req.Source, req.Destination, req.Type, flags, data); err != nil {
		return fmt.Errorf("mount: %w", err)
	}
	return nil
}

func bindGuestMount(source, target string, flags uintptr, data string) error {
	if err := prepareGuestBindTarget(source, target); err != nil {
		return err
	}
	if err := guestMount(source, target, "", flags, data); err != nil {
		return fmt.Errorf("bind mount: %w", err)
	}

	remountFlags := flags | unix.MS_BIND | unix.MS_REMOUNT
	if remountFlags == unix.MS_BIND|unix.MS_REMOUNT {
		return nil
	}
	if err := guestMount("", target, "", remountFlags, ""); err != nil {
		return fmt.Errorf("remount bind: %w", err)
	}
	return nil
}

func parseGuestMountOptions(options []string) (uintptr, string) {
	var flags uintptr
	var data []string
	for _, opt := range options {
		entry, ok := guestMountFlags[opt]
		if !ok || entry.flag == 0 {
			data = append(data, opt)
			continue
		}
		if entry.clear {
			flags &^= entry.flag
		} else {
			flags |= entry.flag
		}
	}
	return flags, strings.Join(data, ",")
}
