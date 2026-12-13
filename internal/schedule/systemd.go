package schedule

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rexovas/session-protect/internal/binpath"
	"github.com/rexovas/session-protect/internal/config"
)

// On Linux the daily backup is a systemd user timer. Persistent=true runs a
// backup missed while the machine was off as soon as it is back, the way
// launchd's RunAtLoad catches up on macOS. User units normally stop when
// the user's last login session ends; on a headless machine (a VM reached
// over ssh) lingering keeps the timer running with nobody logged in.

const unitName = "session-protect-backup"

func unitDir(home string) string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "systemd", "user")
	}
	return filepath.Join(home, ".config", "systemd", "user")
}

// ServiceUnit renders the one-shot backup service.
func ServiceUnit(binary string) string {
	return fmt.Sprintf(`[Unit]
Description=session-protect daily backup

[Service]
Type=oneshot
ExecStart=%s backup
Nice=10
IOSchedulingClass=idle
`, systemdQuote(binary))
}

// TimerUnit renders the daily timer.
func TimerUnit(hour int, minute int) string {
	return fmt.Sprintf(`[Unit]
Description=session-protect daily backup

[Timer]
OnCalendar=*-*-* %02d:%02d:00
Persistent=true
RandomizedDelaySec=60

[Install]
WantedBy=timers.target
`, hour, minute)
}

// systemdQuote quotes a path for ExecStart when it contains spaces.
func systemdQuote(path string) string {
	if !strings.ContainsAny(path, " \t\"") {
		return path
	}
	return strconv.Quote(path)
}

func systemctl(args ...string) ([]byte, error) {
	return exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
}

func installSystemd(cfg config.Config, stdout io.Writer, stderr io.Writer) int {
	binary, err := binpath.Current()
	if err != nil {
		fmt.Fprintf(stderr, "schedule install failed: %v\n", err)
		return 1
	}
	hour, minute, err := cfg.Schedule.Clock()
	if err != nil {
		fmt.Fprintf(stderr, "schedule install failed: %v\n", err)
		return 1
	}
	home, _ := os.UserHomeDir()
	dir := unitDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fmt.Fprintf(stderr, "schedule install failed: %v\n", err)
		return 1
	}
	for name, content := range map[string]string{
		unitName + ".service": ServiceUnit(binary),
		unitName + ".timer":   TimerUnit(hour, minute),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			fmt.Fprintf(stderr, "schedule install failed: %v\n", err)
			return 1
		}
	}
	if out, err := systemctl("daemon-reload"); err != nil {
		fmt.Fprintf(stderr, "schedule install failed: systemctl --user daemon-reload: %v: %s\n", err, strings.TrimSpace(string(out)))
		return 1
	}
	if out, err := systemctl("enable", "--now", unitName+".timer"); err != nil {
		fmt.Fprintf(stderr, "schedule install failed: enabling the timer: %v: %s\n", err, strings.TrimSpace(string(out)))
		return 1
	}

	fmt.Fprintln(stdout, "Installed daily backup schedule")
	fmt.Fprintf(stdout, "  timer   %s\n", filepath.Join(dir, unitName+".timer"))
	fmt.Fprintf(stdout, "  runs    daily at %02d:%02d (a run missed while off happens at next boot)\n", hour, minute)
	fmt.Fprintf(stdout, "  binary  %s\n", binary)
	fmt.Fprintf(stdout, "  log     journalctl --user -u %s\n", unitName)
	if !lingering() {
		if out, err := exec.Command("loginctl", "enable-linger").CombinedOutput(); err != nil {
			fmt.Fprintf(stdout, "\n  The timer only runs while you are logged in. To run it on a headless\n  machine, enable lingering (may need admin): loginctl enable-linger %s\n  (%s)\n", os.Getenv("USER"), strings.TrimSpace(string(out)))
		} else {
			fmt.Fprintln(stdout, "  linger  enabled, so it runs with nobody logged in")
		}
	}
	return 0
}

// lingering reports whether the user's systemd instance outlives their
// login sessions.
func lingering() bool {
	out, err := exec.Command("loginctl", "show-user", strconv.Itoa(os.Getuid()), "-p", "Linger", "--value").Output()
	return err == nil && strings.TrimSpace(string(out)) == "yes"
}

func inspectSystemd() Agent {
	var agent Agent
	home, err := os.UserHomeDir()
	if err != nil {
		return agent
	}
	if _, err := os.Stat(filepath.Join(unitDir(home), unitName+".timer")); err != nil {
		return agent
	}
	agent.Installed = true
	if out, err := systemctl("is-active", unitName+".timer"); err != nil || strings.TrimSpace(string(out)) != "active" {
		return agent
	}
	agent.Loaded = true
	out, err := systemctl("show", unitName+".service", "-p", "ExecMainStatus", "-p", "ExecMainStartTimestampMonotonic")
	if err != nil {
		return agent
	}
	agent.LastExit, agent.HasExit = parseSystemdExit(string(out))
	return agent
}

// parseSystemdExit reads the service's last exit status from systemctl
// show; a service that never ran has a zero start timestamp and no status.
func parseSystemdExit(shown string) (int, bool) {
	values := map[string]string{}
	for _, line := range strings.Split(shown, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			values[key] = value
		}
	}
	if values["ExecMainStartTimestampMonotonic"] == "" || values["ExecMainStartTimestampMonotonic"] == "0" {
		return 0, false
	}
	code, err := strconv.Atoi(values["ExecMainStatus"])
	if err != nil {
		return 0, false
	}
	return code, true
}

func statusSystemd(stdout io.Writer) int {
	agent := inspectSystemd()
	switch {
	case !agent.Installed:
		fmt.Fprintln(stdout, "schedule: not installed")
		return 1
	case !agent.Loaded:
		fmt.Fprintf(stdout, "schedule: timer installed but not active (systemctl --user enable --now %s.timer)\n", unitName)
		return 1
	}
	fmt.Fprintf(stdout, "schedule: installed and active (systemd user timer %s)\n", unitName)
	if !lingering() {
		fmt.Fprintln(stdout, "  note: lingering is off, so it only runs while you are logged in")
	}
	return 0
}

func uninstallSystemd(stdout io.Writer, stderr io.Writer) int {
	_, _ = systemctl("disable", "--now", unitName+".timer")
	home, _ := os.UserHomeDir()
	for _, name := range []string{unitName + ".timer", unitName + ".service"} {
		if err := os.Remove(filepath.Join(unitDir(home), name)); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(stderr, "schedule uninstall failed: %v\n", err)
			return 1
		}
	}
	_, _ = systemctl("daemon-reload")
	fmt.Fprintln(stdout, "Removed backup schedule")
	return 0
}

// reloadSystemd re-reads the units. systemd resolves ExecStart when the
// service starts, so a replaced binary needs nothing more.
func reloadSystemd(stdout io.Writer, stderr io.Writer) int {
	if !inspectSystemd().Installed {
		fmt.Fprintln(stdout, "schedule: not installed; nothing to reload")
		return 0
	}
	if out, err := systemctl("daemon-reload"); err != nil {
		fmt.Fprintf(stderr, "schedule reload failed: %v: %s\n", err, strings.TrimSpace(string(out)))
		return 1
	}
	if out, err := systemctl("enable", "--now", unitName+".timer"); err != nil {
		fmt.Fprintf(stderr, "schedule reload failed: %v: %s\n", err, strings.TrimSpace(string(out)))
		return 1
	}
	fmt.Fprintln(stdout, "Reloaded daily backup schedule")
	return 0
}
