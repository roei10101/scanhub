package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunCommands(t *testing.T) {
	cases := []struct {
		args     []string
		code     int
		inStdout string
		inStderr string
	}{
		{[]string{"version"}, 0, "scanhub dev", ""},
		{[]string{"help"}, 0, "commands:", ""},
		{nil, 2, "", "usage:"},
		{[]string{"serve", "now"}, 2, "", "usage:"},
		{[]string{"reset-password"}, 2, "", "usage:"},
		{[]string{"reset-password", "a@example.com", "b@example.com"}, 2, "", "usage:"},
		{[]string{"launch"}, 2, "", `unknown command "launch"`},
	}
	for _, c := range cases {
		var out, errOut bytes.Buffer
		code := run(c.args, &out, &errOut)
		if code != c.code || !strings.Contains(out.String(), c.inStdout) || !strings.Contains(errOut.String(), c.inStderr) {
			t.Errorf("run(%v) = %d, stdout %q, stderr %q", c.args, code, out.String(), errOut.String())
		}
	}
}

func TestRunRejectsMissingConfig(t *testing.T) {
	t.Setenv("SCANHUB_DATABASE_URL", "")
	t.Setenv("SCANHUB_JWT_SECRET", "")
	var out, errOut bytes.Buffer
	if code := run([]string{"serve"}, &out, &errOut); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "invalid configuration") {
		t.Errorf("stderr %q", errOut.String())
	}
}
