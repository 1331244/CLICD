package lxc

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestTransferIdentityWritesCannotEscapeGuestRoot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("LXC restore is Linux only")
	}
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "etc")); err != nil {
		t.Fatal(err)
	}
	if err := safeTransferWrite(root, "etc/hostname", "new-name\n", os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("guest parent symlink escaped root")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatal("modified host path outside restored guest")
	}
}

func TestOwnershipRewriteHonorsCancellationAndPreservesUnchangedSetID(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux ownership semantics")
	}
	root := t.TempDir()
	file := filepath.Join(root, "owned")
	if err := os.WriteFile(file, []byte("data"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(file)
	if err := rewriteTransferIDs(context.Background(), root, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(file)
	if before.Mode() != after.Mode() {
		t.Fatal("unchanged ownership cleared guest set-ID bits")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rewriteTransferIDs(ctx, root, 0, 0, 0, 0); err != context.Canceled {
		t.Fatal("ownership pass ignored cancellation")
	}
}

func TestParseSubIDRangeBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subuid")
	for _, value := range []string{
		"-1:65536",          // negative start
		"4294967296:65536",  // start outside the 32-bit ID space
		"4294901761:65536",  // 65536-id range crossing 2^32
		"4294967295:65536",  // same, at the upper edge
		"100000:65535",      // fewer than 65536 ids
		"100000:4294967296", // count outside the 32-bit ID space
	} {
		if err := os.WriteFile(path, []byte("root:"+value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := parseSubIDRange(path, "root"); err == nil {
			t.Fatalf("accepted invalid subordinate ID range %q", value)
		}
	}
	if err := os.WriteFile(path, []byte("root:100000:65536\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := parseSubIDRange(path, "root"); err != nil || got != 100000 {
		t.Fatalf("valid subordinate ID range = %d, %v", got, err)
	}

	// These starts fit in an int on 64-bit hosts, including the range whose
	// exclusive end is exactly 2^32.
	for _, tc := range []struct {
		value string
		start int64
	}{
		{"3000000000:65536", 3000000000},
		{"4294901760:65536", 4294901760},
	} {
		if err := os.WriteFile(path, []byte("root:"+tc.value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := parseSubIDRange(path, "root")
		if strconv.IntSize == 32 {
			if err == nil {
				t.Fatalf("accepted subordinate ID range %q on 32-bit host", tc.value)
			}
			continue
		}
		if err != nil || int64(got) != tc.start {
			t.Fatalf("subordinate ID range %q = %d, %v, want %d", tc.value, got, err, tc.start)
		}
	}
}
