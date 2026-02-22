# vz-container Makefile

.PHONY: all build vminitd initrd proto clean

# Default target
all: build vminitd initrd

# Build vz-container for macOS
build:
	go build -o vz-container .
	codesign --entitlements entitlements.plist -f -s - ./vz-container

# Generate protobuf code (uses buf from PATH)
proto:
	buf generate

# Build vminitd for Linux/arm64
vminitd: proto
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o vminitd ./cmd/vminitd

# Create initrd with vminitd (no device nodes required, vminitd creates them)
INITRD_DIR := .initrd
initrd: vminitd
	rm -rf $(INITRD_DIR)
	mkdir -p $(INITRD_DIR)/{bin,dev,proc,sys,run,etc,tmp,root}
	cp vminitd $(INITRD_DIR)/init
	chmod +x $(INITRD_DIR)/init
	cd $(INITRD_DIR) && find . | cpio -o -H newc 2>/dev/null | gzip > ../initrd.img
	@echo "Created initrd.img ($(shell du -h initrd.img | cut -f1))"

# Boot test with custom initrd
boot-test: build initrd
	./vz-container boot -kernel ~/.vz-container/kernel/kata-vmlinux -initrd initrd.img -v

# Clean build artifacts
clean:
	rm -f vz-container vminitd initrd.img
	rm -rf $(INITRD_DIR)
	rm -f proto/*.pb.go

# Show help
help:
	@echo "vz-container Makefile targets:"
	@echo "  all         - Build everything (vz-container, vminitd, initrd)"
	@echo "  build       - Build vz-container for macOS"
	@echo "  proto       - Generate protobuf code"
	@echo "  vminitd     - Build vminitd for Linux/arm64"
	@echo "  initrd      - Create initrd.img with vminitd"
	@echo "  boot-test   - Boot VM with custom initrd"
	@echo "  clean       - Remove build artifacts"
