// filesystem.go - Volume and filesystem support for container VMs.
//
// VirtioFS device creation is delegated to vzkit.CreateVirtioFSDevices.
// Rosetta support is handled by addRosettaSupport in vm.go.
// This file is kept for any future container-specific filesystem logic.
package main
