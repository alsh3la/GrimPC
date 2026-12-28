# Grim PC Health

One file for Windows 10 and 11: `GrimPCHealth.exe`. No installation, no account. The newest one is under [Releases](../../releases).

| Tool | What it does |
| --- | --- |
| **What changed** | Notes once a day how the PC is set up: drivers, updates, sound, screens, power, startup, tasks, services, programs, network and system settings. Compare any day with now, and put settings back. |
| **Sound guard** | Keeps the sound devices you chose, for everything and for single apps. If another program keeps switching them, it steps aside for 15 minutes. |
| **Program X-ray** | Who signed a program, where it came from and what it can do. Then runs it inside Windows Sandbox and lists its files, registry changes, servers and startup entries. |
| **Screen** | Measures the light the screen really gives, with the iPhone (Screen meter in Grim) or by eye, and corrects brightness curve and white. |

## Good to know

- Windows asks for permission only when a change needs an administrator.
- Windows Sandbox needs Windows Pro. Turning it on turns on Hyper-V, which can slow down or stop Android emulators and other virtual machines.
- Per-app sound devices use the same calls as Windows' own sound settings. They are not documented, so a Windows update could break them.
- The screen correction doesn't work with HDR on, and is not in recordings.
- The phone reaches the PC only while the measuring window is open, and only with the code on the screen.

## Where things are

`%LOCALAPPDATA%\GrimPC`: settings, snapshots, reports and the log.

## The code

`app/` is Go without other packages; `app/web/` is the window (plain JavaScript); `tests/windows.py` runs the finished program on Windows at GitHub.

Build it with `cd app && go build -ldflags "-s -w -H windowsgui" -o GrimPCHealth.exe .`, or on GitHub: Actions, Build, Run workflow. With a number such as `1.0.0` it also publishes that version.

`app/web/qr.js` is [qrcode-generator](https://github.com/kazuhikoarase/qrcode-generator) by Kazuhiko Arase (MIT).
