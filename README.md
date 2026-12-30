# DriveBridge

Browse, view, copy, move, rename and delete files between a Windows or Arch Linux PC and an Android phone while the app is open on both.

![DriveBridge on a PC, connected to a phone](docs/pc.png)

## Install

Download the files for your devices from the [latest release](../../releases/latest).

**Windows 10 or 11:** open `DriveBridge.exe`; there is nothing to install. Windows may warn that the app is from an unknown publisher, because it is not signed with a paid certificate: choose **More info**, then **Run anyway**. If the firewall asks, choose **Allow**.

**Arch Linux (64-bit Intel or AMD):** in the folder you downloaded it to, run

    sudo pacman -U drivebridge-*.pkg.tar.zst

and open DriveBridge from your applications menu. It gets its own window if Chromium, Chrome, Brave, Edge or Vivaldi is installed; otherwise it opens in a browser tab. If you use a firewall, allow port 47810 for TCP and UDP.

**Android 8 or newer:** open `DriveBridge.apk` on the phone and allow installing from that source. In the app, tap **Allow access** and turn on access to all files.

## Connect

1. Put both devices on the same Wi-Fi or network and open DriveBridge on both.
2. Press **Pair** on either one.
3. Check that both screens show the same six digits, and confirm on both.

They reconnect by themselves after that.

## Use it away from home

Paired devices can also share files over the internet, for example with the phone on mobile data. This is off until you switch it on.

1. Press the globe button at the top on both devices, choose **Turn on**, and sign in to [Tailscale](https://tailscale.com) with the same account. It is free for personal use, and the Tailscale app is not needed.
2. Connect the two once on the same network, so that they learn how to find each other.

After that they connect by themselves from anywhere while DriveBridge is open on both. At home they use the faster direct connection. Files stay encrypted between your devices, also when Tailscale has to pass the data along. Controlling the PC only works on the same network.

To remove a device completely, also delete it in your [Tailscale account](https://login.tailscale.com/admin/machines).
## Control the PC from the phone

This works with Windows, and with Linux desktops such as Hyprland and Sway. GNOME and KDE do not support it yet.

This is off until you switch it on. On the PC, press **Phone control: off** at the top of the window and choose **Allow**. Then press **Control PC** on the phone.

- Tap to click, tap twice to double-click, hold to right-click, and drag to move things or select.
- Two fingers up or down scroll. Pinch to zoom, and use three fingers to move the zoomed view.
- The keyboard button opens the phone's keyboard. Ctrl, Alt, the Windows key, Tab, Esc and arrows are next to it.
- **PC keys** opens a keyboard whose keys can be held down, several at once, as on a real PC: hold W to walk, W and Shift to run. Phone keyboards cannot do this, because they never tell an app that a key is still held.
- The screen is sent as video at up to 60 pictures a second. If the Wi-Fi is slow, the picture gets less sharp first.
- A label stays on the PC's screen while it is being controlled. Click it, or **Stop** in the DriveBridge window, to switch control off.
- Sound stays on the PC. The lock screen, administrator prompts and programs running as administrator cannot be controlled, and protected video may look black.
- On Linux, held keys and symbols follow the US keyboard layout.
## Good to know

- Pictures, videos, music, PDFs and text open inside the app and are streamed, not saved. **Open in app** fetches a temporary copy for other formats and removes it when DriveBridge closes.
- **Copy** and **Move** send files to the folder that is open on the other device. A move deletes the original only after the copy's checksum matches.
- Files deleted from the PC go to its Recycle Bin where the drive has one, or to the Trash on Linux. **Files deleted from the phone are gone for good.**
- A paired device can reach everything on the shared drives, so pair only your own devices. **Forget** removes a pairing.
- Android does not let any app into other apps' private folders, such as `Android/data`.

## How it works

`core/` is a Go program with the pairing, encryption, file operations and interface. It is the whole Windows and Linux app and also runs inside the Android app in `android/`. The devices talk directly to each other over TLS 1.3 on port 47810 (TCP, plus UDP for discovery). No server is involved, unless you switch on use away from home, which goes through Tailscale.

## Build

Windows, from `core/` (the first line makes the icon and version details):

    go run github.com/tc-hib/go-winres@latest make --arch amd64
    GOOS=windows go build -trimpath -ldflags "-s -w -H windowsgui" -o ../DriveBridge.exe .

Arch Linux:

    cd packaging/arch && makepkg -si

Android, on Linux:

    KEYSTORE_PASS=your-password ANDROID_NDK=/path/to/ndk ANDROID_JAR=/path/to/android.jar android/build.sh

The first build creates `android/signing.jks`. It is not in this repository. Keep it and its password private, and keep a copy: Android only installs an update signed with the same key.

`tests/` holds the end-to-end scripts used during development; adjust their paths before running them.
