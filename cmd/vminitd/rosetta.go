//go:build linux

package main

import (
	"log"
	"os"
	"syscall"
)

// mountRosetta mounts the Rosetta directory share and registers binfmt_misc.
func mountRosetta() {
	// 1. Mount Rosetta share
	rosettaPath := "/mnt/rosetta"
	if err := os.MkdirAll(rosettaPath, 0755); err != nil {
		log.Printf("vminitd: mkdir rosetta: %v", err)
		return
	}

	// The tag "rosetta" is set in vm.go
	if err := syscall.Mount("rosetta", rosettaPath, "virtiofs", syscall.MS_RDONLY, ""); err != nil {
		// If mount fails, likely not enabled on host
		return
	}
	log.Println("vminitd: mounted Rosetta")

	// 2. Register binfmt_misc
	// Ensure binfmt_misc is mounted
	if _, err := os.Stat("/proc/sys/fs/binfmt_misc/register"); os.IsNotExist(err) {
		// Try to mount it
		if err := syscall.Mount("binfmt_misc", "/proc/sys/fs/binfmt_misc", "binfmt_misc", 0, ""); err != nil {
			log.Printf("vminitd: mount binfmt_misc: %v", err)
			return
		}
	}

	// Register Rosetta
	// Magic bytes for x86_64 ELF
	// Format: :name:type:offset:magic:mask:interpreter:flags
	// Magic: \x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x3e\x00
	// Mask:  \xff\xff\xff\xff\xff\xfe\xfe\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff
	// Interpreter: /mnt/rosetta/rosetta
	// Flags: OC (Open binary, Credentials)

	// Note: The magic/mask above is standard for x86_64.
	// Actually, simpler registration often used for Rosetta:
	// :rosetta:M::\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x3e\x00:\xff\xff\xff\xff\xff\xfe\xfe\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff:/mnt/rosetta/rosetta:OC

	entry := ":rosetta:M::\\x7fELF\\x02\\x01\\x01\\x00\\x00\\x00\\x00\\x00\\x00\\x00\\x00\\x00\\x02\\x00\\x3e\\x00:\\xff\\xff\\xff\\xff\\xff\\xfe\\xfe\\x00\\xff\\xff\\xff\\xff\\xff\\xff\\xff\\xff\\xfe\\xff\\xff\\xff:/mnt/rosetta/rosetta:OC\n"

	f, err := os.OpenFile("/proc/sys/fs/binfmt_misc/register", os.O_WRONLY, 0)
	if err != nil {
		log.Printf("vminitd: open binfmt_misc register: %v", err)
		return
	}
	defer f.Close()

	if _, err := f.WriteString(entry); err != nil {
		log.Printf("vminitd: register rosetta: %v", err)
		return
	}

	log.Println("vminitd: registered Rosetta binfmt")
}
