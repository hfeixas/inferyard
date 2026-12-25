package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
)

func linuxRAM(root fs.FS) (int64, error) {
	info, err := fs.ReadFile(root, "proc/meminfo")
	if err != nil {
		return 0, err
	}
	var kib int64
	for line := range strings.Lines(string(info)) {
		if strings.HasPrefix(line, "MemAvailable:") {
			if _, err := fmt.Sscanf(line, "MemAvailable: %d kB", &kib); err != nil || kib < 0 || kib > math.MaxInt64>>10 {
				return 0, errors.New("invalid MemAvailable in /proc/meminfo")
			}
			break
		}
	}
	if kib == 0 {
		return 0, errors.New("no available RAM reported by /proc/meminfo")
	}
	available := kib << 10
	membership, err := fs.ReadFile(root, "proc/self/cgroup")
	if errors.Is(err, fs.ErrNotExist) { // kernel without cgroups
		return available, nil
	}
	if err != nil {
		return 0, err
	}
	var group string
	var v1 bool
	for line := range strings.Lines(string(membership)) {
		id, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ":")
		controllers, dir, ok := strings.Cut(rest, ":")
		if !ok || !path.IsAbs(dir) {
			return 0, errors.New("invalid /proc/self/cgroup")
		}
		if slices.Contains(strings.Split(controllers, ","), "memory") {
			group, v1 = dir, true // memory belongs to v1 on a hybrid host
			break
		}
		if id == "0" && controllers == "" {
			group = dir
		}
	}
	if group == "" {
		return available, nil
	}
	mounts, err := fs.ReadFile(root, "proc/self/mountinfo")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(mounts)) {
		left, right, _ := strings.Cut(line, " - ")
		if !strings.HasPrefix(right, "cgroup") {
			continue
		}
		m, opts := strings.Fields(left), strings.Fields(right)
		if len(m) < 5 || len(opts) < 3 {
			return 0, errors.New("invalid cgroup mount in /proc/self/mountinfo")
		}
		if v1 {
			if opts[0] != "cgroup" || !slices.Contains(strings.Split(opts[2], ","), "memory") {
				continue
			}
		} else if opts[0] != "cgroup2" {
			continue
		}
		// A container may see a subtree mounted at its cgroup root. Walk
		// every visible ancestor: systemd often limits a slice, not a unit.
		unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
		base := unescape.Replace(m[4])
		subtree := unescape.Replace(m[3])
		rel := path.Clean(group)
		if rel == subtree {
			rel = "/"
		} else {
			rel = strings.TrimPrefix(rel, subtree+"/")
			rel = path.Join("/", rel)
		}
		for ; ; rel = path.Dir(rel) {
			dir := strings.TrimPrefix(path.Join(base, rel), "/")
			room, err := cgroupRoom(root, dir, v1)
			if err != nil {
				return 0, err
			}
			available = min(available, room)
			if rel == "/" {
				break
			}
		}
	}
	return available, nil
}

func cgroupRoom(root fs.FS, dir string, v1 bool) (int64, error) {
	limits := []string{"memory.max", "memory.high"}
	usage, cache := "memory.current", "inactive_file"
	if v1 {
		limits = []string{"memory.limit_in_bytes"}
		usage, cache = "memory.usage_in_bytes", "total_inactive_file"
	}
	limit := int64(math.MaxInt64)
	for _, name := range limits {
		b, err := fs.ReadFile(root, path.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) { // no controller or global root
			continue
		}
		if err != nil {
			return 0, err
		}
		value := strings.TrimSpace(string(b))
		if value == "max" {
			continue
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid cgroup %s", name)
		}
		limit = min(limit, n)
	}
	if limit == math.MaxInt64 {
		return limit, nil
	}
	b, err := fs.ReadFile(root, path.Join(dir, usage))
	if err != nil {
		return 0, err
	}
	used, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || used < 0 {
		return 0, fmt.Errorf("invalid cgroup %s", usage)
	}
	// File cache from staging the weights is charged to the cgroup but
	// reclaimable. With no breakdown, count all current usage against it.
	if stats, err := fs.ReadFile(root, path.Join(dir, "memory.stat")); err == nil {
		for line := range strings.Lines(string(stats)) {
			if value, ok := strings.CutPrefix(line, cache+" "); ok {
				if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && n > 0 && n <= used {
					used -= n
				}
				break
			}
		}
	}
	return max(0, limit-used), nil
}
