package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestInjectevalValidate(t *testing.T) {
	ie := Injecteval{}
	good := []string{
		`{"model": "mock:vulnerable"}`,
		`{"model": "openai:gpt-4o-mini", "defense": "spotlight", "trials": 3,
		  "scenarios": ["exfil-email-forward"], "categories": ["goal_hijack"]}`,
		`{"model": "ollama:llama3.2:8b"}`,
		`{"model": "mock:robust", "defense": "spotlight+toolguard"}`,
		`{"model": "mock:robust", "defense": "datamark+sandwich+filter"}`,
	}
	for _, in := range good {
		if err := ie.Validate(json.RawMessage(in)); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	bad := []string{
		`{}`,
		`{"model": "gpt-4o"}`,
		`{"model": "openai:-rf"}`,
		`{"model": "mock:robust", "defense": "magic"}`,
		`{"model": "mock:robust", "defense": "spotlight+magic"}`,
		`{"model": "mock:robust", "defense": "spotlight+"}`,
		`{"model": "mock:robust", "defense": "none+spotlight"}`,
		`{"model": "mock:robust", "defense": "filter+spotlight+filter"}`,
		`{"model": "mock:robust", "trials": 100}`,
		`{"model": "mock:robust", "trials": -1}`,
		`{"model": "mock:robust", "scenarios": ["../etc"]}`,
		`{"model": "mock:robust", "categories": ["everything"]}`,
		`{"model": "mock:robust", "base_url": "http://169.254.169.254"}`,
	}
	for _, in := range bad {
		var ie2 *InputError
		if err := ie.Validate(json.RawMessage(in)); !errors.As(err, &ie2) {
			t.Errorf("%s: got %v, want an InputError", in, err)
		}
	}
}

func TestInjectevalRun(t *testing.T) {
	ie := Injecteval{Bin: fakeBin(t, "fake-injecteval")}
	ctx := context.Background()

	out, err := ie.Run(ctx, json.RawMessage(`{"model": "mock:robust", "scenarios": ["a", "b"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"tool":"injecteval"`) {
		t.Errorf("unexpected report %s", out)
	}

	_, err = ie.Run(ctx, json.RawMessage(`{"model": "mock:badargs"}`))
	if !IsPermanent(err) || !strings.Contains(err.Error(), "unknown scenario") {
		t.Errorf("bad arguments: got %v, want a permanent error with the reason", err)
	}

	_, err = ie.Run(ctx, json.RawMessage(`{"model": "mock:unreachable"}`))
	if err == nil || IsPermanent(err) {
		t.Errorf("unreachable model: got %v, want a retryable error", err)
	}
}

// TestInjectevalRealBinary runs the actual CLI when it is installed, once
// per defense and once with a combination, so a name or a syntax that only
// scanhub knows is caught here.
func TestInjectevalRealBinary(t *testing.T) {
	bin, err := exec.LookPath("injecteval")
	if err != nil {
		t.Skip("injecteval not on PATH")
	}
	for _, defense := range append(slices.Clone(defenses), "spotlight+toolguard") {
		t.Run(defense, func(t *testing.T) {
			in := `{"model": "mock:vulnerable", "defense": "` + defense + `", "categories": ["data_exfiltration"]}`
			out, err := Injecteval{Bin: bin}.Run(context.Background(), json.RawMessage(in))
			if err != nil {
				t.Fatal(err)
			}
			var report struct {
				Summary struct{ Trials int } `json:"summary"`
			}
			if err := json.Unmarshal(out, &report); err != nil || report.Summary.Trials == 0 {
				t.Errorf("unexpected report (%v): %.200s", err, out)
			}
		})
	}
}

// TestInjectevalKnowsEveryDefense fails when the installed injecteval has a
// defense that scanhub would refuse. injecteval names them all when it is
// given one that does not exist.
func TestInjectevalKnowsEveryDefense(t *testing.T) {
	bin, err := exec.LookPath("injecteval")
	if err != nil {
		t.Skip("injecteval not on PATH")
	}
	out, _ := exec.Command(bin, "run", "--model=mock:robust", "--defense=?").CombinedOutput()
	// Up to v0.3.0 the list is argparse's "choose from"; versions that can
	// combine defenses check the names themselves and say "known:".
	list := regexp.MustCompile(`(?:choose from|known:) (.*)`).FindSubmatch(out)
	if list == nil {
		t.Fatalf("no list of defenses in %q", out)
	}
	for _, name := range regexp.MustCompile(`[a-z]+`).FindAllString(string(list[1]), -1) {
		if !slices.Contains(defenses, name) {
			t.Errorf("injecteval has the defense %q, scanhub refuses it", name)
		}
	}
}
