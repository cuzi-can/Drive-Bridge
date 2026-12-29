//go:build linux && !android

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func init() {
	runnable += ".desktop .appimage .sh .bash .zsh .fish .run .bin .py .pl .rb .flatpakref .flatpakrepo .deb .rpm .zst "
}

// Kinds of mounts that are drives a person would recognise.
var driveTypes = " ext2 ext3 ext4 btrfs xfs f2fs zfs bcachefs jfs reiserfs ntfs ntfs3 fuseblk vfat exfat iso9660 udf hfsplus apfs nfs nfs4 cifs smb3 fuse.sshfs fuse.rclone "

func systemRoots() []Root {
	out := []Root{}
	home, err := os.UserHomeDir()
	if err == nil && filepath.IsAbs(home) && home != "/" {
		out = append(out, Root{Name: "Home", Path: filepath.Clean(home)})
	}
	out = append(out, Root{Name: "System", Path: "/"})
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return out
	}
	defer f.Close()
	return append(out, mountedDrives(f, home)...)
}

func mountedDrives(r io.Reader, home string) []Root {
	var out []Root
	system := "" // the device that holds /
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		left, right, ok := strings.Cut(sc.Text(), " - ")
		l, r := strings.Fields(left), strings.Fields(right)
		if !ok || len(l) < 5 || len(r) < 2 || !strings.Contains(driveTypes, " "+r[0]+" ") {
			continue
		}
		at, dev := unescapeMount(l[4]), r[1]
		if at == "/" {
			system = dev
			continue
		}
		if dev == system || seen[dev] || at == home {
			continue
		}
		skip := false
		for _, p := range []string{"/boot", "/efi", "/usr", "/var", "/etc", "/snap", "/proc", "/sys", "/dev", "/tmp"} {
			skip = skip || under(at, p)
		}
		if skip {
			continue
		}
		seen[dev] = true
		out = append(out, Root{Name: filepath.Base(at), Path: at})
	}
	return out
}

// unescapeMount undoes the \040 style escapes used for spaces in mountinfo.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// offLimits hides the kernel's virtual files, which are endless or not files at all.
func offLimits(p string) bool { return under(p, "/proc") || under(p, "/sys") || under(p, "/dev") }

var umask = func() os.FileMode {
	m := syscall.Umask(0o077)
	syscall.Umask(m)
	return os.FileMode(m)
}()

// finishFile gives a received file the permissions a newly saved file gets.
func finishFile(p string) { os.Chmod(p, 0o666&^umask) }

func defaultTemp() string {
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "drivebridge")
	}
	return filepath.Join(os.TempDir(), "drivebridge-"+strconv.Itoa(os.Getuid()))
}

func deviceOf(p string) (uint64, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Dev), nil
}

// trash follows the freedesktop.org Trash specification, which file managers
// such as Dolphin, Nautilus and Thunar use. It never deletes anything itself.
func trash(p string) error {
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		base = filepath.Join(home, ".local", "share")
	}
	bin := filepath.Join(base, "Trash")
	if under(bin, p) || under(p, bin) {
		return errors.New("the Trash itself cannot be deleted from here")
	}
	err := trashInto(bin, p, p)
	if !crossDevice(err) {
		return err
	}
	// Another drive: it has a Trash of its own at its top folder.
	dev, err := deviceOf(p)
	if err != nil {
		return err
	}
	top := filepath.Dir(p)
	for top != "/" {
		if d, err := deviceOf(filepath.Dir(top)); err != nil || d != dev {
			break
		}
		top = filepath.Dir(top)
	}
	uid := strconv.Itoa(os.Getuid())
	bin = filepath.Join(top, ".Trash-"+uid)
	shared := filepath.Join(top, ".Trash")
	if fi, err := os.Lstat(shared); err == nil && fi.IsDir() && fi.Mode()&os.ModeSticky != 0 {
		bin = filepath.Join(shared, uid)
	}
	if under(bin, p) || under(p, bin) {
		return errors.New("the Trash itself cannot be deleted from here")
	}
	rel, err := filepath.Rel(top, p)
	if err != nil {
		return err
	}
	if err := trashInto(bin, p, rel); err != nil {
		return errors.New("this drive has no usable Trash, so the item was not deleted")
	}
	return nil
}

func trashInto(bin, p, recorded string) error {
	files, info := filepath.Join(bin, "files"), filepath.Join(bin, "info")
	for _, d := range []string{files, info} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	if fi, err := os.Lstat(bin); err != nil || !fi.IsDir() || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return os.ErrPermission
	}
	name := filepath.Base(p)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		note := filepath.Join(info, name+".trashinfo")
		dst := filepath.Join(files, name)
		f, err := os.OpenFile(note, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			if _, e := os.Lstat(dst); e == nil {
				f.Close()
				os.Remove(note)
				err = os.ErrExist
			}
		}
		if errors.Is(err, os.ErrExist) && i < 100000 {
			name = fmt.Sprintf("%s.%d%s", stem, i, ext)
			continue
		}
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(f, "[Trash Info]\nPath=%s\nDeletionDate=%s\n",
			(&url.URL{Path: recorded}).EscapedPath(), time.Now().Format("2006-01-02T15:04:05"))
		if e := f.Close(); err == nil {
			err = e
		}
		if err == nil {
			err = os.Rename(p, dst)
		}
		if err != nil {
			os.Remove(note)
		}
		return err
	}
}

func shellOpen(target string) error {
	cmd := exec.Command("xdg-open", target)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second): // some openers stay until the program closes
		return nil
	}
}

func openLocal(p string) error {
	if shellOpen(p) != nil {
		return errors.New("no program on this PC is set up to open this type of file")
	}
	return nil
}

func browser(url, dataDir string) *exec.Cmd {
	for _, name := range []string{"chromium", "google-chrome-stable", "google-chrome", "brave", "brave-browser", "microsoft-edge-stable", "vivaldi-stable", "chromium-browser"} {
		exe, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		args := []string{"--app=" + url, "--user-data-dir=" + filepath.Join(dataDir, "window-"+name), "--class=DriveBridge",
			"--no-first-run", "--no-default-browser-check", "--disable-background-mode", "--disable-sync",
			"--password-store=basic", "--autoplay-policy=no-user-gesture-required", "--window-size=1240,820"}
		if os.Getuid() == 0 { // Chromium refuses to start as root otherwise
			args = append(args, "--no-sandbox")
		}
		return exec.Command(exe, args...)
	}
	return nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "DriveBridge could not start:", err)
	exec.Command("notify-send", "DriveBridge could not start", err.Error()).Run()
	os.Exit(1)
}
