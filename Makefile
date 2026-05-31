# vz-container Makefile

.PHONY: all build vminitd initrd proto kernel clean help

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

# Create initrd with vminitd (no device nodes required, vminitd creates them).
# The file list is sorted and gzip -n is used so the archive is reproducible.
INITRD_DIR := .initrd
BOOT_KERNEL ?=
BOOT_INITRD ?= initrd.img
initrd: vminitd
	rm -rf $(INITRD_DIR)
	mkdir -p $(INITRD_DIR)/bin $(INITRD_DIR)/dev $(INITRD_DIR)/proc $(INITRD_DIR)/sys $(INITRD_DIR)/run $(INITRD_DIR)/etc $(INITRD_DIR)/tmp $(INITRD_DIR)/root
	cp vminitd $(INITRD_DIR)/init
	chmod +x $(INITRD_DIR)/init
	cd $(INITRD_DIR) && find . | LC_ALL=C sort | cpio -o -H newc --quiet | gzip -n > ../initrd.img
	@size=$$(du -h initrd.img | cut -f1); echo "Created initrd.img ($$size)"

# Fetch and verify the guest kernel into ~/.vz-container/kernel/vmlinuz.
kernel:
	./scripts/bootstrap-kernel.sh

# Boot test with custom initrd
boot-test: build initrd
	./vz-container boot $(if $(BOOT_KERNEL),-kernel $(BOOT_KERNEL),) -initrd $(BOOT_INITRD) -v

# Clean build artifacts
clean:
	rm -f vz-container vminitd initrd.img
	rm -rf $(INITRD_DIR)

# Show help
help:
	@echo "vz-container Makefile targets:"
	@echo "  all         - Build everything (vz-container, vminitd, initrd)"
	@echo "  build       - Build vz-container for macOS"
	@echo "  proto       - Generate protobuf code"
	@echo "  vminitd     - Build vminitd for Linux/arm64"
	@echo "  initrd      - Create initrd.img with vminitd"
	@echo "  kernel      - Fetch and verify the guest kernel (Alpine virt)"
	@echo "  boot-test   - Boot VM with custom initrd"
	@echo "                override with BOOT_KERNEL=/path/to/Image BOOT_INITRD=/path/to/initrd"
	@echo "  clean       - Remove build artifacts"
