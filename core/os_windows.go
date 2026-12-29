package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const caseInsensitive = true

func init() {
	// Never show "please insert a disk" boxes for empty card readers.
	windows.SetErrorMode(windows.SEM_FAILCRITICALERRORS | windows.SEM_NOOPENFILEERRORBOX)
}

func systemRoots() []Root {
	mask, _ := windows.GetLogicalDrives()
	out := []Root{}
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		path := string(rune('A'+i)) + `:\`
		p, _ := windows.UTF16PtrFromString(path)
		name := "Drive"
		switch windows.GetDriveType(p) {
		case windows.DRIVE_NO_ROOT_DIR:
			continue
		case windows.DRIVE_REMOTE:
			name = "Network drive"
		case windows.DRIVE_CDROM:
			name = "Disc drive"
		case windows.DRIVE_REMOVABLE:
			name = "Removable drive"
			fallthrough
		default:
			var label [261]uint16
			if windows.GetVolumeInformation(p, &label[0], 261, nil, nil, nil, nil, 0) == nil && label[0] != 0 {
				name = windows.UTF16ToString(label[:])
			}
		}
		out = append(out, Root{Name: name + " (" + path[:2] + ")", Path: path})
	}
	return out
}

func diskSpace(path string) (total, free uint64) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil || windows.GetDiskFreeSpaceEx(p, &free, &total, nil) != nil {
		return 0, 0
	}
	return total, free
}

// offLimits reports locations that are not real files.
func offLimits(string) bool { return false }

// finishFile gives a received file its normal permissions.
func finishFile(string) {}

func defaultTemp() string { return filepath.Join(os.TempDir(), "DriveBridge") }

func crossDevice(err error) bool { return errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) }

type shFileOp struct {
	hwnd     uintptr
	fn       uint32
	from, to *uint16
	flags    uint16
	aborted  int32
	mappings uintptr
	title    *uint16
}

var shFileOperation = windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW")

// trash sends the item to the Recycle Bin (drives without one delete it).
func trash(p string) error {
	from, err := windows.UTF16FromString(p)
	if err != nil {
		return err
	}
	from = append(from, 0) // the list ends with two zeros
	const foDelete, silent, noConfirm, allowUndo, noErrorUI = 3, 0x4, 0x10, 0x40, 0x400
	op := shFileOp{fn: foDelete, from: &from[0], flags: silent | noConfirm | allowUndo | noErrorUI}
	r, _, _ := shFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	if _, err := os.Lstat(p); r == 0 && op.aborted == 0 && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.New("Windows could not delete this item: it may be open in another program or protected")
}

func shellOpen(target string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, t, nil, nil, windows.SW_SHOWNORMAL)
}

func openLocal(p string) error {
	if shellOpen(p) != nil {
		return errors.New("no program on this PC is set up to open this type of file")
	}
	return nil
}

func browser(url, dataDir string) *exec.Cmd {
	for _, sub := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`, `BraveSoftware\Brave-Browser\Application\brave.exe`} {
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "ProgramW6432", "LocalAppData"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			exe := filepath.Join(base, sub)
			if _, err := os.Stat(exe); err != nil {
				continue
			}
			go keepTaskbarIcon(exe)
			prof := "window-" + strings.TrimSuffix(filepath.Base(exe), ".exe")
			return exec.Command(exe, "--app="+url, "--user-data-dir="+filepath.Join(dataDir, prof),
				"--no-first-run", "--no-default-browser-check", "--disable-background-mode", "--disable-sync",
				"--autoplay-policy=no-user-gesture-required", "--window-size=1240,820")
		}
	}
	return nil
}

var (
	user32             = windows.NewLazySystemDLL("user32.dll")
	getWindowText      = user32.NewProc("GetWindowTextW")
	sendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
	loadIconScaled     = windows.NewLazySystemDLL("comctl32.dll").NewProc("LoadIconWithScaleDown")
)

// keepTaskbarIcon gives our browser window the full-size program icon. The
// browser only sets a tiny page icon, which the taskbar stretches, and sets it
// again when the page loads, so this keeps checking while the program runs.
// Both icon sizes are set: with only the big one, the taskbar can go on
// showing the page icon the first time the program is used.
func keepTaskbarIcon(exe string) {
	const wmGetIcon, wmSetIcon, iconSmall, iconBig, abortIfHung, size = 0x7F, 0x80, 0, 1, 0x2, 64
	var self windows.Handle
	if windows.GetModuleHandleEx(0, nil, &self) != nil || loadIconScaled.Find() != nil {
		return
	}
	name, _ := windows.UTF16PtrFromString("APP")
	var icon uintptr
	loadIconScaled.Call(uintptr(self), uintptr(unsafe.Pointer(name)), size, size, uintptr(unsafe.Pointer(&icon)))
	if icon == 0 {
		return
	}
	send := func(w windows.HWND, msg, wp, lp uintptr) (res uintptr, ok bool) {
		r, _, _ := sendMessageTimeout.Call(uintptr(w), msg, wp, lp, abortIfHung, 500, uintptr(unsafe.Pointer(&res)))
		return res, r != 0
	}
	each := windows.NewCallback(func(w windows.HWND, _ uintptr) uintptr {
		var title [32]uint16
		getWindowText.Call(uintptr(w), uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
		if windows.UTF16ToString(title[:]) != "DriveBridge" || !windows.IsWindowVisible(w) || !ownedBy(w, exe) {
			return 1
		}
		for _, kind := range []uintptr{iconBig, iconSmall} {
			if cur, ok := send(w, wmGetIcon, kind, 0); ok && cur != icon {
				send(w, wmSetIcon, kind, icon)
			}
		}
		return 1
	})
	for {
		windows.EnumWindows(each, nil)
		time.Sleep(250 * time.Millisecond)
	}
}

// ownedBy reports whether the window belongs to the given program.
func ownedBy(w windows.HWND, exe string) bool {
	var pid uint32
	windows.GetWindowThreadProcessId(w, &pid)
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	return windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil && strings.EqualFold(windows.UTF16ToString(buf[:n]), exe)
}

func fatal(err error) {
	t, _ := syscall.UTF16PtrFromString("DriveBridge could not start.\n\n" + err.Error())
	h, _ := syscall.UTF16PtrFromString("DriveBridge")
	windows.MessageBox(0, t, h, windows.MB_ICONERROR)
	os.Exit(1)
}
