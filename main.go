package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/tmc/vz-container/codesign"
)

var (
	// Global flags
	verbose bool
	dataDir string
)

func init() {
	flag.BoolVar(&verbose, "v", false, "verbose output")
	flag.StringVar(&dataDir, "data-dir", "", "data directory for images and containers (default: ~/.vz-container)")
}

var (
	e2e = flag.Bool("e2e", false, "run end-to-end test mode (non-interactive)")
)

func main() {
	flag.Parse()
	if *e2e {
		runE2ETest()
		return
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Ensure binary is signed with virtualization entitlements
	// This will ad-hoc sign and re-exec if needed
	if err := codesign.EnsureSigned(""); err != nil {
		fatalf("codesign: %v", err)
	}

	// Set default data directory
	if dataDir == "" {
		home, _ := os.UserHomeDir()
		dataDir = home + "/.vz-container"
	}

	// Ensure data directory exists
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		fatalf("create data directory: %v", err)
	}

	args := flag.Args()
	if len(args) == 0 {
		usage()
		os.Exit(1)
	}

	// Set up signal handling
	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()

	var err error
	switch args[0] {
	case "run":
		err = cmdRun(ctx, args[1:])
	case "boot":
		err = cmdBoot(ctx, args[1:])
	case "pull":
		err = cmdPull(ctx, args[1:])
	case "images":
		err = cmdImages(ctx, args[1:])
	case "ps":
		err = cmdPS(ctx, args[1:])
	case "stop":
		err = cmdStop(ctx, args[1:])
	case "rm":
		err = cmdRemove(ctx, args[1:])
	case "exec":
		err = cmdExec(ctx, args[1:])
	case "stats":
		err = cmdStats(ctx, args[1:])
	case "cp":
		err = cmdCopy(ctx, args[1:])
	case "version":
		fmt.Println(versionInfo())
	case "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", args[0])
		usage()
		os.Exit(1)
	}

	if err != nil {
		fatalf("%v", err)
	}
}

func usage() {
	fmt.Print(`vz-container - Run Linux containers in Apple VZ VMs

Usage:
  vz-container [flags] <command> [args]

Commands:
  run IMAGE [CMD]    Run a container from an OCI image
  boot               Boot kernel directly (for testing)
  pull IMAGE         Pull an image from a registry
  images             List local images
  ps                 List running containers
  stop CONTAINER     Stop a running container
  rm CONTAINER       Remove a container
  exec CONTAINER CMD Run a command in a running container
  stats CONTAINER    Show container resource statistics
  cp SRC DEST        Copy files between host and container
  version            Show version
  help               Show this help

Flags:
  -v                 Verbose output
  -data-dir PATH     Data directory (default: ~/.vz-container)

Examples:
  vz-container run alpine /bin/sh
  vz-container run -p 8080:80 nginx
  vz-container run -v /host:/container alpine cat /container/file
  vz-container pull docker.io/library/alpine:latest

`)
}

func fatalf(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}

func logf(format string, args ...interface{}) {
	if verbose {
		fmt.Printf(format+"\n", args...)
	}
}
