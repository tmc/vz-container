//go:build linux

package main

// OCISpec is a minimal OCI runtime spec (config.json).
type OCISpec struct {
	Root     OCIRoot    `json:"root"`
	Process  OCIProcess `json:"process"`
	Hostname string     `json:"hostname,omitempty"`
	Mounts   []OCIMount `json:"mounts"`
	Linux    OCILinux   `json:"linux"`
}

// OCIRoot describes the container's root filesystem.
type OCIRoot struct {
	Path     string `json:"path"`
	Readonly bool   `json:"readonly"`
}

// OCIProcess describes the process to run inside the container.
type OCIProcess struct {
	Terminal        bool             `json:"terminal"`
	User            OCIUser          `json:"user"`
	Args            []string         `json:"args"`
	Env             []string         `json:"env"`
	Cwd             string           `json:"cwd"`
	NoNewPrivileges bool             `json:"noNewPrivileges,omitempty"`
	Capabilities    *OCICapabilities `json:"capabilities,omitempty"`
	Rlimits         []OCIRlimit      `json:"rlimits,omitempty"`
}

// OCIUser describes the user identity for a process.
type OCIUser struct {
	UID            uint32   `json:"uid"`
	GID            uint32   `json:"gid"`
	AdditionalGids []uint32 `json:"additionalGids,omitempty"`
}

// OCICapabilities describes Linux capabilities for a process.
type OCICapabilities struct {
	Bounding    []string `json:"bounding,omitempty"`
	Effective   []string `json:"effective,omitempty"`
	Inheritable []string `json:"inheritable,omitempty"`
	Permitted   []string `json:"permitted,omitempty"`
	Ambient     []string `json:"ambient,omitempty"`
}

// OCIRlimit describes a POSIX resource limit.
type OCIRlimit struct {
	Type string `json:"type"`
	Hard uint64 `json:"hard"`
	Soft uint64 `json:"soft"`
}

// OCIMount describes a mount point.
type OCIMount struct {
	Destination string   `json:"destination"`
	Type        string   `json:"type"`
	Source      string   `json:"source"`
	Options     []string `json:"options,omitempty"`
}

// OCILinux contains Linux-specific configuration.
type OCILinux struct {
	Sysctl     map[string]string `json:"sysctl,omitempty"`
	Resources  *OCIResources     `json:"resources,omitempty"`
	Namespaces []OCINamespace    `json:"namespaces,omitempty"`
}

// OCINamespace describes a Linux namespace entry.
type OCINamespace struct {
	Type string `json:"type"`
	Path string `json:"path,omitempty"`
}

// OCIResources describes cgroup resource limits.
type OCIResources struct {
	Memory *OCIMemory `json:"memory,omitempty"`
	CPU    *OCICPU    `json:"cpu,omitempty"`
	Pids   *OCIPids   `json:"pids,omitempty"`
}

// OCIMemory describes memory cgroup limits.
type OCIMemory struct {
	Limit *int64 `json:"limit,omitempty"`
	Swap  *int64 `json:"swap,omitempty"`
}

// OCICPU describes CPU cgroup limits.
type OCICPU struct {
	Quota  *int64 `json:"quota,omitempty"`
	Period *int64 `json:"period,omitempty"`
}

// OCIPids describes pids cgroup limits.
type OCIPids struct {
	Limit *int64 `json:"limit,omitempty"`
}
