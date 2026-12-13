package scanner

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRunCapturesOutputAndExitCode(t *testing.T) {
	res, err := run(context.Background(), command{
		bin: "sh", args: []string{"-c", "cat; echo oops >&2; exit 3"},
		stdin: []byte("hello"), dir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.stdout) != "hello" || res.exitCode != 3 || tail(res.stderr) != "oops" {
		t.Errorf("got %+v", res)
	}
}

func TestRunKillsOnTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	// The child sleep must die too, or Wait blocks on the shared pipe.
	_, err := run(ctx, command{bin: "sh", args: []string{"-c", "sleep 30 & sleep 30"}, dir: t.TempDir()})
	if !IsPermanent(err) || !strings.Contains(err.Error(), "in time") {
		t.Errorf("got %v, want a permanent timeout error", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("run took %v after the deadline", time.Since(start))
	}
}

func TestRunRejectsHugeOutput(t *testing.T) {
	_, err := run(context.Background(), command{
		bin: "sh", args: []string{"-c", "head -c 20000000 /dev/zero"}, dir: t.TempDir(),
	})
	if !IsPermanent(err) {
		t.Errorf("got %v, want a permanent error", err)
	}
}

func TestRunMissingBinaryIsPermanent(t *testing.T) {
	_, err := run(context.Background(), command{bin: "definitely-not-installed-xyz", dir: t.TempDir()})
	if !IsPermanent(err) {
		t.Errorf("got %v, want a permanent error", err)
	}
}

func TestBuildEnvPassesOnlyAllowlisted(t *testing.T) {
	src := map[string]string{"PATH": "/bin", "SECRET": "x", "INJECTEVAL_API_KEY": "k"}
	env := buildEnv("/tmp/h", []string{"INJECTEVAL_API_KEY", "UNSET"}, func(k string) string { return src[k] })
	got := strings.Join(env, " ")
	if strings.Contains(got, "SECRET") || !strings.Contains(got, "INJECTEVAL_API_KEY=k") || strings.Contains(got, "UNSET") {
		t.Errorf("env = %v", env)
	}
}
