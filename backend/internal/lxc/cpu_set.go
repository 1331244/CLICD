package lxc

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"clicd/internal/config"
)

const cpuCgroupRoot = "/sys/fs/cgroup"

// A fractional vCPU still needs one logical CPU on which to run. CPU time is
// accounted separately by cpu.max, so the percentage does not affect this set.
func selectContainerCPUs(available, name string, vcpu float64) (string, error) {
	if vcpu <= 0 || math.IsNaN(vcpu) || math.IsInf(vcpu, 0) {
		return "", fmt.Errorf("invalid vCPU count %g", vcpu)
	}
	var cpus []int
	last := -1
	for _, group := range strings.Split(strings.TrimSpace(available), ",") {
		first, end, isRange := strings.Cut(group, "-")
		low, err := strconv.Atoi(first)
		if err != nil || low < 0 || low > 65535 || low <= last {
			return "", fmt.Errorf("invalid effective CPU list %q", available)
		}
		high := low
		if isRange {
			high, err = strconv.Atoi(end)
			if err != nil || high < low || high > 65535 {
				return "", fmt.Errorf("invalid effective CPU list %q", available)
			}
		}
		for cpu := low; cpu <= high; cpu++ {
			cpus = append(cpus, cpu)
		}
		last = high
	}
	count := int(math.Min(math.Ceil(vcpu), float64(len(cpus))))
	id, err := strconv.ParseUint(strings.TrimPrefix(name, "ct-"), 10, 64)
	if err != nil || !strings.HasPrefix(name, "ct-") {
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(name))
		id = uint64(hash.Sum32())
	}
	start := int(id % uint64(len(cpus)))
	// Rotate the starting position per instance so small plans don't all run
	// on the first CPU. Sort the selected set before emitting kernel syntax.
	selected := append([]int(nil), cpus[start:min(start+count, len(cpus))]...)
	selected = append(selected, cpus[:count-len(selected)]...)
	sort.Ints(selected)
	values := make([]string, len(selected))
	for i, cpu := range selected {
		values[i] = strconv.Itoa(cpu)
	}
	return strings.Join(values, ","), nil
}

// The init process may be in a child cgroup such as init.scope. Only write to
// the LXC payload limit cgroup, never to a monitor or any host ancestor.
func containerCPUPayloadPath(content, name string) (string, error) {
	for _, line := range strings.Split(content, "\n") {
		path, ok := strings.CutPrefix(line, "0::")
		if !ok || !filepath.IsAbs(path) || filepath.Clean(path) != path {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		for index, part := range parts {
			if part == "lxc.payload."+name || (part == name && index > 0 && parts[index-1] == "lxc") {
				return "/" + strings.Join(parts[:index+1], "/"), nil
			}
		}
	}
	return "", fmt.Errorf("cannot locate LXC payload cgroup for %s", name)
}

func applyContainerCPUSet(payload, name string, vcpu float64) error {
	path := filepath.Join(payload, "cpuset.cpus")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, statErr := os.Stat(payload); statErr == nil {
				fmt.Fprintf(os.Stderr, "Warning: the cpuset controller is unavailable for %s\n", name)
				return nil
			}
		}
		return fmt.Errorf("check LXC CPU set for %s: %w", name, err)
	}
	available, err := os.ReadFile(filepath.Join(filepath.Dir(payload), "cpuset.cpus.effective"))
	if err != nil {
		return fmt.Errorf("read parent CPU set for %s: %w", name, err)
	}
	mask, err := selectContainerCPUs(string(available), name, vcpu)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return fmt.Errorf("open LXC CPU set for %s: %w", name, err)
	}
	_, writeErr := file.WriteString(mask + "\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("set LXC CPU set for %s: %w", name, err)
	}
	return nil
}

// ReconcileRunningCPUSets updates guests that have outlived a CLICD restart.
func (m *Manager) ReconcileRunningCPUSets() {
	for _, c := range config.AppConfig.Containers {
		if c.IsKVM() || c.Template == "imported" || c.VCPU <= 0 {
			continue
		}
		name := c.LxcName()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		status, err := exec.CommandContext(ctx, "lxc-info", "-n", name, "-sH").Output()
		cancel()
		if err != nil || strings.TrimSpace(string(status)) != "RUNNING" {
			continue
		}
		if err := m.applyRunningCPUSet(name, c.VCPU); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to reconcile CPU set for %s: %v\n", name, err)
		}
	}
}

func (m *Manager) applyRunningCPUSet(name string, vcpu float64) error {
	if vcpu <= 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(cpuCgroupRoot, "cpuset.cpus.effective")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // The host does not provide a cgroup v2 cpuset controller.
		}
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "lxc-info", "-n", name, "-pH").Output()
	if err != nil {
		return fmt.Errorf("query LXC init process for %s: %w", name, err)
	}
	pid := strings.TrimSpace(string(output))
	if n, err := strconv.Atoi(pid); err != nil || n <= 0 {
		return fmt.Errorf("LXC init process unavailable for %s", name)
	}
	data, err := os.ReadFile(filepath.Join("/proc", pid, "cgroup"))
	if err != nil {
		return fmt.Errorf("read LXC cgroup for %s: %w", name, err)
	}
	path, err := containerCPUPayloadPath(string(data), name)
	if err != nil {
		return err
	}
	return applyContainerCPUSet(filepath.Join(cpuCgroupRoot, path), name, vcpu)
}
