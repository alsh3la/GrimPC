package main

import (
	"os/exec"
	"testing"
	"time"
)

// Only where there is a sound device: gives a running program a device, reads it back, and takes it away again.
func TestAppDevice(t *testing.T) {
	err := withSounds(func(s *winSounds) error {
		list, err := s.Devices()
		if err != nil {
			return err
		}
		var out *Device
		for i := range list {
			if list[i].Flow == playback && list[i].Ready {
				out = &list[i]
			}
		}
		if out == nil {
			t.Log("no sound device")
			return nil
		}
		for _, name := range []string{"ping.exe", "powershell.exe"} {
			args := map[string][]string{"powershell.exe": {"-NoProfile", "-Command", `$p=New-Object Media.SoundPlayer "$env:SystemRoot\Media\Alarm01.wav"; $p.PlayLooping(); Start-Sleep 30`}, "ping.exe": {"-n", "20", "127.0.0.1"}}[name]
			c := exec.Command(name, args...)
			if err := c.Start(); err != nil {
				t.Log(name, err)
				continue
			}
			time.Sleep(4 * time.Second)
			pid := uint32(c.Process.Pid)
			had, e1 := s.AppDevice(pid, playback)
			e2 := s.SetAppDevice(pid, playback, out.ID)
			has, e3 := s.AppDevice(pid, playback)
			e4 := s.SetAppDevice(pid, playback, "")
			end, e5 := s.AppDevice(pid, playback)
			t.Log(name, pid, "had", had, e1, "set", e2, "has", has, e3, "clear", e4, "end", end, e5)
			for _, a := range s.Apps() {
				if a.PID == pid {
					t.Log("has sound open:", a.Playing)
				}
			}
			if name == "powershell.exe" && has != out.ID {
				t.Errorf("%s has %q, not %q", name, has, out.ID)
			}
			c.Process.Kill()
		}
		return nil
	})
	if err != nil {
		t.Log(err)
	}
}
