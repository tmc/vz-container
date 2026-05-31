//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
)

const linuxDefaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

type parsedProcessConfig struct {
	Spec        ProcessSpec
	FullOCI     bool
	RootPath    string
	Hostname    string
	Resources   *ResourceSpec
	CgroupsPath string
}

type ociRootSpec struct {
	Path string `json:"path"`
}

type ociLinuxSpec struct {
	Resources   *ResourceSpec `json:"resources,omitempty"`
	CgroupsPath string        `json:"cgroupsPath,omitempty"`
}

type ResourceSpec struct {
	Memory *MemoryResourceSpec `json:"memory,omitempty"`
	CPU    *CPUResourceSpec    `json:"cpu,omitempty"`
	Pids   *PidsResourceSpec   `json:"pids,omitempty"`
}

type MemoryResourceSpec struct {
	Limit *int64 `json:"limit,omitempty"`
	Swap  *int64 `json:"swap,omitempty"`
}

type CPUResourceSpec struct {
	Quota  *int64 `json:"quota,omitempty"`
	Period *int64 `json:"period,omitempty"`
}

type PidsResourceSpec struct {
	Limit *int64 `json:"limit,omitempty"`
}

func parseProcessConfig(data []byte) (parsedProcessConfig, error) {
	var cfg parsedProcessConfig
	if len(data) == 0 {
		return cfg, nil
	}

	var probe struct {
		Process  json.RawMessage `json:"process"`
		Root     json.RawMessage `json:"root"`
		Linux    json.RawMessage `json:"linux"`
		Hostname *string         `json:"hostname"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return cfg, fmt.Errorf("parse json: %w", err)
	}

	fullOCI := len(probe.Process) != 0 || len(probe.Root) != 0 || len(probe.Linux) != 0 || probe.Hostname != nil
	if !fullOCI {
		if err := json.Unmarshal(data, &cfg.Spec); err != nil {
			return cfg, fmt.Errorf("parse process spec: %w", err)
		}
		return cfg, nil
	}

	if len(probe.Process) == 0 {
		return cfg, processErrorf(codes.InvalidArgument, "runtime spec without process field present")
	}
	if len(probe.Root) == 0 {
		return cfg, processErrorf(codes.InvalidArgument, "runtime spec without root field present")
	}

	if err := json.Unmarshal(probe.Process, &cfg.Spec); err != nil {
		return cfg, fmt.Errorf("parse oci process: %w", err)
	}
	var root ociRootSpec
	if err := json.Unmarshal(probe.Root, &root); err != nil {
		return cfg, fmt.Errorf("parse oci root: %w", err)
	}
	if len(probe.Linux) != 0 {
		var linux ociLinuxSpec
		if err := json.Unmarshal(probe.Linux, &linux); err != nil {
			return cfg, fmt.Errorf("parse oci linux: %w", err)
		}
		cfg.Resources = linux.Resources
		cfg.CgroupsPath = linux.CgroupsPath
	}
	if err := applyOCIProcessDefaults(&cfg.Spec, processDefaultsRootfsPath(root.Path)); err != nil {
		return cfg, err
	}
	cfg.FullOCI = true
	cfg.RootPath = root.Path
	if probe.Hostname != nil {
		cfg.Hostname = *probe.Hostname
	}
	return cfg, nil
}

func writeOCIHostname(rootPath, hostname string) error {
	if rootPath == "" || hostname == "" {
		return nil
	}
	etc := filepath.Join(rootPath, "etc")
	if err := os.MkdirAll(etc, 0755); err != nil {
		return fmt.Errorf("mkdir etc: %w", err)
	}
	if err := os.WriteFile(filepath.Join(etc, "hostname"), []byte(hostname), 0644); err != nil {
		return fmt.Errorf("write hostname: %w", err)
	}
	return nil
}

func applyOCIHostname(sysRoot, rootPath, hostname string) error {
	if hostname == "" {
		return nil
	}
	if err := writeSysctls(sysRoot, map[string]string{"kernel.hostname": hostname}); err != nil {
		return fmt.Errorf("set kernel hostname: %w", err)
	}
	return writeOCIHostname(rootPath, hostname)
}

func applyOCIProcessDefaults(spec *ProcessSpec, rootPath string) error {
	if spec.Cwd == "" {
		spec.Cwd = "/"
	}
	user, home, err := resolveProcessUser(rootPath, spec.User)
	if err != nil {
		return err
	}
	spec.User = user
	if !envHas(spec.Env, "PATH") {
		spec.Env = append(spec.Env, "PATH="+linuxDefaultPath)
	}
	if !envHas(spec.Env, "HOME") {
		spec.Env = append(spec.Env, "HOME="+home)
	}
	if spec.Terminal && !envHas(spec.Env, "TERM") {
		spec.Env = append(spec.Env, "TERM=xterm")
	}
	return nil
}

func envHas(env []string, key string) bool {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

type passwdEntry struct {
	name  string
	uid   uint32
	gid   uint32
	home  string
	shell string
}

type groupEntry struct {
	name  string
	gid   uint32
	users []string
}

func resolveProcessUser(rootPath string, user *ProcessSpecUser) (*ProcessSpecUser, string, error) {
	if user == nil {
		user = &ProcessSpecUser{}
	}
	out := *user
	home := "/"
	userString := user.Username
	if userString == "" {
		userString = fmt.Sprintf("%d:%d", user.UID, user.GID)
	}
	userArg, groupArg, _ := strings.Cut(userString, ":")
	uidArg, uidOK := parseID(userArg)
	gidArg, gidOK := parseID(groupArg)

	users, err := parsePasswdFile(filepath.Join(rootPath, "etc", "passwd"))
	if err != nil {
		return nil, "", err
	}
	var matchedUserName string
	if u, ok := matchPasswdUser(users, userArg, uidArg, uidOK, out.UID); ok {
		matchedUserName = u.name
		out.UID = u.uid
		out.GID = u.gid
		home = u.home
	} else if userArg != "" {
		if !uidOK {
			return nil, "", processErrorf(codes.InvalidArgument, "no passwd entries for user %q", userArg)
		}
		out.UID = uidArg
	}
	if home == "/" && out.UID == 0 {
		home = "/root"
	}

	if groupArg == "" && matchedUserName == "" {
		out.Groups = uniqueGIDs(append(out.Groups, out.GID))
		return &out, home, nil
	}
	groups, err := parseGroupFile(filepath.Join(rootPath, "etc", "group"))
	if err != nil {
		return nil, "", err
	}
	matchedGroups := matchGroups(groups, groupArg, gidArg, gidOK, matchedUserName)
	if groupArg != "" {
		if len(matchedGroups) > 0 {
			out.GID = matchedGroups[0].gid
		} else {
			if !gidOK {
				return nil, "", processErrorf(codes.InvalidArgument, "no group entries for group %q", groupArg)
			}
			out.GID = gidArg
		}
	}
	for _, g := range matchedGroups {
		out.Groups = append(out.Groups, g.gid)
	}
	out.Groups = uniqueGIDs(append(out.Groups, out.GID))
	return &out, home, nil
}

func parseID(s string) (uint32, bool) {
	if s == "" {
		return 0, false
	}
	id, err := strconv.ParseUint(s, 10, 32)
	return uint32(id), err == nil
}

func parsePasswdFile(name string) ([]passwdEntry, error) {
	data, err := os.ReadFile(name)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read passwd: %w", err)
	}
	var entries []passwdEntry
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) != 7 {
			return nil, processErrorf(codes.InvalidArgument, "parse passwd entry %q", line)
		}
		uid, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil {
			return nil, processErrorf(codes.InvalidArgument, "parse passwd uid %q", fields[2])
		}
		gid, err := strconv.ParseUint(fields[3], 10, 32)
		if err != nil {
			return nil, processErrorf(codes.InvalidArgument, "parse passwd gid %q", fields[3])
		}
		entries = append(entries, passwdEntry{
			name:  fields[0],
			uid:   uint32(uid),
			gid:   uint32(gid),
			home:  fields[5],
			shell: fields[6],
		})
	}
	return entries, nil
}

func matchPasswdUser(users []passwdEntry, userArg string, uidArg uint32, uidOK bool, defaultUID uint32) (passwdEntry, bool) {
	for _, u := range users {
		switch {
		case userArg == "" && u.uid == defaultUID:
			return u, true
		case uidOK && userArg != "" && u.uid == uidArg:
			return u, true
		case !uidOK && userArg != "" && u.name == userArg:
			return u, true
		}
	}
	return passwdEntry{}, false
}

func parseGroupFile(name string) ([]groupEntry, error) {
	data, err := os.ReadFile(name)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read group: %w", err)
	}
	var entries []groupEntry
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) != 4 {
			return nil, processErrorf(codes.InvalidArgument, "parse group entry %q", line)
		}
		gid, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil {
			return nil, processErrorf(codes.InvalidArgument, "parse group gid %q", fields[2])
		}
		users := strings.Split(fields[3], ",")
		if fields[3] == "" {
			users = nil
		}
		entries = append(entries, groupEntry{
			name:  fields[0],
			gid:   uint32(gid),
			users: users,
		})
	}
	return entries, nil
}

func matchGroups(groups []groupEntry, groupArg string, gidArg uint32, gidOK bool, matchedUserName string) []groupEntry {
	var matched []groupEntry
	for _, g := range groups {
		switch {
		case groupArg == "" && containsString(g.users, matchedUserName):
			matched = append(matched, g)
		case gidOK && groupArg != "" && g.gid == gidArg:
			matched = append(matched, g)
		case !gidOK && groupArg != "" && g.name == groupArg:
			matched = append(matched, g)
		}
	}
	return matched
}

func containsString(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func uniqueGIDs(gids []uint32) []uint32 {
	seen := make(map[uint32]bool, len(gids))
	out := gids[:0]
	for _, gid := range gids {
		if seen[gid] {
			continue
		}
		seen[gid] = true
		out = append(out, gid)
	}
	return out
}
