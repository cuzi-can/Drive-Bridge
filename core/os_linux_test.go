//go:build linux && !android

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMountedDrives(t *testing.T) {
	const m = `22 1 0:20 / /proc rw - proc proc rw
30 1 0:25 /@ / rw shared:1 - btrfs /dev/nvme0n1p2 rw,subvol=/@
31 30 0:25 /@home /home rw - btrfs /dev/nvme0n1p2 rw
32 30 0:25 /@log /var/log rw - btrfs /dev/nvme0n1p2 rw
33 30 259:1 / /boot rw - vfat /dev/nvme0n1p1 rw
34 30 8:1 / /mnt/data rw - ext4 /dev/sda1 rw
35 30 8:17 / /run/media/me/My\040USB rw - exfat /dev/sdb1 rw
36 30 0:40 / /tmp rw - tmpfs tmpfs rw
37 30 8:1 /sub /srv/bind rw - ext4 /dev/sda1 rw
`
	got := mountedDrives(strings.NewReader(m), "/home/me")
	if len(got) != 2 || got[0].Path != "/mnt/data" || got[1].Path != "/run/media/me/My USB" || got[1].Name != "My USB" {
		t.Fatal(got)
	}
}

func TestTrash(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(d, "share"))
	for i, want := range []string{"a b%.txt", "a b%.2.txt"} {
		p := filepath.Join(d, "a b%.txt")
		os.WriteFile(p, []byte{byte(i)}, 0o600)
		if err := trash(p); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(d, "share/Trash/files", want)); err != nil || b[0] != byte(i) {
			t.Fatal(err)
		}
		n, _ := os.ReadFile(filepath.Join(d, "share/Trash/info", want+".trashinfo"))
		if !strings.Contains(string(n), "Path="+d+"/a%20b%25.txt\nDeletionDate=20") {
			t.Fatal(string(n))
		}
	}
	if trash(d) == nil {
		t.Fatal("a folder that contains the Trash must be refused")
	}
}

func TestRootsNest(t *testing.T) {
	setRoots([]Root{{"Home", "/home/me", 0, 0}, {"System", "/", 0, 0}})
	defer setRoots(nil)
	if _, r, _ := check("/home/me/x"); r.Name != "Home" {
		t.Fatal(r)
	}
	if _, r, _ := check("/etc"); r.Name != "System" {
		t.Fatal(r)
	}
	if _, _, err := check("/proc/1"); err == nil {
		t.Fatal("/proc must be hidden")
	}
	if _, err := change(Op{Op: "trash", Path: "/home/me"}); err == nil || !strings.Contains(err.Error(), "whole drive") {
		t.Fatal(err)
	}
}
