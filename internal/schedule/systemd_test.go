package schedule

import (
	"strings"
	"testing"
)

func TestSystemdUnits(t *testing.T) {
	service := ServiceUnit("/Users/me/My Tools/session-protect")
	if !strings.Contains(service, `ExecStart="/Users/me/My Tools/session-protect" backup`) {
		t.Fatalf("service does not quote a path with spaces:\n%s", service)
	}
	if !strings.Contains(ServiceUnit("/usr/local/bin/sp"), "ExecStart=/usr/local/bin/sp backup\n") {
		t.Fatal("plain path should not be quoted")
	}
	timer := TimerUnit(3, 7)
	for _, want := range []string{"OnCalendar=*-*-* 03:07:00", "Persistent=true", "WantedBy=timers.target"} {
		if !strings.Contains(timer, want) {
			t.Fatalf("timer missing %q:\n%s", want, timer)
		}
	}
}

func TestParseSystemdExit(t *testing.T) {
	cases := []struct {
		shown   string
		code    int
		hasExit bool
	}{
		{"ExecMainStatus=0\nExecMainStartTimestampMonotonic=0\n", 0, false},
		{"ExecMainStatus=0\nExecMainStartTimestampMonotonic=123456\n", 0, true},
		{"ExecMainStatus=1\nExecMainStartTimestampMonotonic=123456\n", 1, true},
		{"", 0, false},
	}
	for _, c := range cases {
		code, hasExit := parseSystemdExit(c.shown)
		if code != c.code || hasExit != c.hasExit {
			t.Fatalf("parseSystemdExit(%q) = %d, %v; want %d, %v", c.shown, code, hasExit, c.code, c.hasExit)
		}
	}
}
