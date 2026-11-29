package lxc

import (
	"context"
	"net"
	"net/netip"
	"reflect"
	"testing"
	"time"

	"clicd/internal/config"
)

func TestCheckIPv6Connectivity_TCPSuccess(t *testing.T) {
	// Start a local TCP listener to simulate an open port
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer l.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	ok := checkIPv6Connectivity(ctx, []string{l.Addr().String()}, nil)
	if !ok {
		t.Errorf("expected checkIPv6Connectivity to succeed with active TCP listener")
	}
}

func TestCheckIPv6Connectivity_PingCommandSuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// "go version" always exits 0
	ok := checkIPv6Connectivity(ctx, nil, [][]string{{"go", "version"}})
	if !ok {
		t.Errorf("expected checkIPv6Connectivity to succeed when ping-like command exits 0")
	}
}

func TestCheckIPv6Connectivity_ICMPFailsButTCPSucceeds(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer l.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Ping command points to a command that fails (exit 1), but TCP succeeds
	failingCmd := [][]string{{"go", "tool", "non_existent_binary_xyz_123"}}
	ok := checkIPv6Connectivity(ctx, []string{l.Addr().String()}, failingCmd)
	if !ok {
		t.Errorf("expected checkIPv6Connectivity to succeed when ICMP fails but TCP succeeds")
	}
}

func TestCheckIPv6Connectivity_AllFail(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// Unreachable TCP address and failing command
	failingCmd := [][]string{{"go", "tool", "non_existent_binary_xyz_123"}}
	unreachableTCP := []string{"127.0.0.1:1"} // Port 1 is not listening

	ok := checkIPv6Connectivity(ctx, unreachableTCP, failingCmd)
	if ok {
		t.Errorf("expected checkIPv6Connectivity to fail when all targets fail")
	}
}

func TestNormalizePublicIPv6PrefixesAcceptsSingleAddress(t *testing.T) {
	items, err := NormalizePublicIPv6Prefixes([]config.PublicIPv6Prefix{
		{Prefix: "2401:B60:003D:0025:0:0:0:2/128", Interface: "eth0", Gateway: "2401:b60:3d:25::1"},
		{Address: "2401:b60:3d:80::2", PrefixLen: 128, Interface: "eth0", Gateway: "2401:b60:3d:80::1", Reserved: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []config.PublicIPv6Prefix{
		{Address: "2401:b60:3d:25::2", Prefix: "2401:b60:3d:25::2/128", PrefixLen: 128, Interface: "eth0", Gateway: "2401:b60:3d:25::1"},
		{Address: "2401:b60:3d:80::2", Prefix: "2401:b60:3d:80::2/128", PrefixLen: 128, Interface: "eth0", Gateway: "2401:b60:3d:80::1", Reserved: true},
	}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("normalized pool = %+v, want %+v", items, want)
	}
}

func TestSelectIPv6AssignmentsFromFixedPool(t *testing.T) {
	prefixes := []IPv6PrefixInfo{
		{Address: "2401:b60:3d:25::2", Prefix: "2401:b60:3d:25::2/128", PrefixLen: 128, Interface: "eth0"},
		{Address: "2401:b60:3d:4c::2", Prefix: "2401:b60:3d:4c::2/128", PrefixLen: 128, Interface: "eth0", Reserved: true},
		{Address: "2401:b60:3d:61::2", Prefix: "2401:b60:3d:61::2/128", PrefixLen: 128, Interface: "eth0"},
		{Address: "2401:b60:3d:6c::2", Prefix: "2401:b60:3d:6c::2/128", PrefixLen: 128, Interface: "eth0"},
		{Address: "2401:b60:3d:6e::2", Prefix: "2401:b60:3d:6e::2/128", PrefixLen: 128, Interface: "eth0"},
		{Address: "2401:b60:3d:80::2", Prefix: "2401:b60:3d:80::2/128", PrefixLen: 128, Interface: "eth0"},
	}
	hostAddresses := map[netip.Addr]bool{netip.MustParseAddr("2401:b60:3d:80::2"): true}
	containers := []config.Container{
		{ID: 1, IPv6: "2401:B60:003D:0061:0:0:0:2"},
		{ID: 2, IPv6Addresses: []config.IPv6Assignment{{Address: "2401:B60:003D:006C:0:0:0:2"}}},
		{ID: 10, IPv6: "2401:b60:3d:25::2"},
	}
	first := config.IPv6Assignment{Address: "2401:b60:3d:25::2", PrefixLen: 128, Interface: "eth0"}
	last := config.IPv6Assignment{Address: "2401:b60:3d:6e::2", PrefixLen: 128, Interface: "eth0"}
	cases := []struct {
		name      string
		requested []string
		count     int
		auto      bool
		want      []config.IPv6Assignment
	}{
		{name: "automatic skips unavailable addresses", count: 2, auto: true, want: []config.IPv6Assignment{first, last}},
		{name: "custom canonicalizes address", requested: []string{"2401:B60:003D:006E:0:0:0:2"}, count: 1, want: []config.IPv6Assignment{last}},
		{name: "custom with automatic fill", requested: []string{"2401:B60:003D:006E:0:0:0:2"}, count: 2, auto: true, want: []config.IPv6Assignment{last, first}},
		{name: "pool exhausted", count: 3, auto: true},
		{name: "outside pool", requested: []string{"2401:b60:3d:25::3"}, count: 1},
		{name: "reserved by configuration", requested: []string{"2401:b60:3d:4c::2"}, count: 1},
		{name: "held by host", requested: []string{"2401:B60:003D:0080:0:0:0:2"}, count: 1},
		{name: "legacy address held by another container", requested: []string{"2401:b60:3d:61::2"}, count: 1},
		{name: "address held by another container", requested: []string{"2401:b60:3d:6c::2"}, count: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectIPv6Assignments(10, tc.requested, tc.count, tc.auto, prefixes, hostAddresses, containers)
			if tc.want == nil {
				if err == nil || len(got) != 0 {
					t.Fatalf("selection = %+v, %v, want an error and no assignments", got, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("selection = %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSelectIPv6AssignmentsFromLegacyPrefix(t *testing.T) {
	prefixes := []IPv6PrefixInfo{
		{Address: "2401:b60:3d:80::2", Prefix: "2401:b60:3d:80::/64", PrefixLen: 64, Interface: "eth0"},
	}
	got, err := selectIPv6Assignments(10, nil, 1, true, prefixes, nil, nil)
	want := []config.IPv6Assignment{{Address: "2401:b60:3d:80::100a", PrefixLen: 64, Interface: "eth0"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("selection = %+v, %v, want %+v", got, err, want)
	}
	if _, err := selectIPv6Assignments(10, []string{"2401:b60:3d:80::2"}, 1, false, prefixes, nil, nil); err == nil {
		t.Fatal("legacy prefix host address was assignable")
	}
}
