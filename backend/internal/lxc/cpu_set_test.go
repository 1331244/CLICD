package lxc

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSelectContainerCPUs(t *testing.T) {
	tests := []struct {
		available string
		name      string
		vcpu      float64
		want      string
	}{
		{"0-1", "ct-12", .25, "0"},
		{"0-1", "ct-13", .25, "1"},
		{"2,4-5,8", "ct-3", 1.25, "2,8"},
		{"2,4-5,8", "ct-2", 2, "5,8"},
		{"2,4-5,8", "ct-2", 5, "2,4,5,8"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/%s/%g", tt.available, tt.name, tt.vcpu), func(t *testing.T) {
			got, err := selectContainerCPUs(tt.available, tt.name, tt.vcpu)
			if err != nil || got != tt.want {
				t.Fatalf("got %q (%v), want %q", got, err, tt.want)
			}
		})
	}
	for _, available := range []string{"", "0-2,2-3", "1000000000", "1-0", "0,", "0-65536"} {
		if _, err := selectContainerCPUs(available, "ct-1", 1); err == nil {
			t.Errorf("accepted invalid CPU list %q", available)
		}
	}
}

func TestContainerCPUPayloadPath(t *testing.T) {
	for content, want := range map[string]string{
		"0::/lxc.payload.ct-12/init.scope\n":                                     "/lxc.payload.ct-12",
		"1:memory:/elsewhere\n0::/system.slice/lxc/ct-12/system.slice/service\n": "/system.slice/lxc/ct-12",
		"0::/lxc.monitor.ct-12\n":                                                "",
		"0::/unrelated/ct-12\n":                                                  "",
		"0::/\n":                                                                 "",
		"0::/lxc.payload.ct-12/../lxc.payload.ct-12\n":                           "",
	} {
		got, err := containerCPUPayloadPath(content, "ct-12")
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%q: got %q (%v), want %q", content, got, err, want)
		}
	}
}

func TestLiveContainerCPUSetPreservesQuotaAndUsesParent(t *testing.T) {
	parent := t.TempDir()
	payload := filepath.Join(parent, "lxc.payload.ct-12")
	if err := os.Mkdir(payload, 0700); err != nil {
		t.Fatal(err)
	}
	for path, value := range map[string]string{
		filepath.Join(parent, "cpuset.cpus.effective"): "4,7\n",
		filepath.Join(payload, "cpuset.cpus"):          "7\n",
		filepath.Join(payload, "cpu.max"):              "12500 100000\n",
	} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		vcpu float64
		want string
	}{{.25, "4\n"}, {1.25, "4,7\n"}} {
		if err := applyContainerCPUSet(payload, "ct-12", tt.vcpu); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{"cpuset.cpus": tt.want, "cpu.max": "12500 100000\n"} {
			data, err := os.ReadFile(filepath.Join(payload, path))
			if err != nil || string(data) != want {
				t.Fatalf("%s: got %q (%v), want %q", path, data, err, want)
			}
		}
	}
}

func TestLiveContainerCPUSetWithoutDelegatedController(t *testing.T) {
	parent := t.TempDir()
	payload := filepath.Join(parent, "lxc.payload.ct-12")
	if err := os.Mkdir(payload, 0700); err != nil {
		t.Fatal(err)
	}
	if err := applyContainerCPUSet(payload, "ct-12", 0.25); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(payload, "cpuset.cpus")); !os.IsNotExist(err) {
		t.Fatalf("missing kernel cpuset file must not be created: %v", err)
	}
}
