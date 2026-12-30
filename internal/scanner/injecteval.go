package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// InjectevalInput is the scan input for kind "injecteval".
type InjectevalInput struct {
	// Model is a provider:model string such as "openai:gpt-4o-mini" or
	// "mock:vulnerable".
	Model string `json:"model"`
	// Defense is a name from defenses, or several joined with "+", which
	// injecteval applies from left to right.
	Defense    string   `json:"defense,omitempty"`
	Trials     int      `json:"trials,omitempty"`
	Scenarios  []string `json:"scenarios,omitempty"`
	Categories []string `json:"categories,omitempty"`
}

const (
	maxTrials    = 20
	maxScenarios = 50
)

var (
	modelRe    = regexp.MustCompile(`^[a-z][a-z0-9_-]*:[A-Za-z0-9][A-Za-z0-9._/:-]{0,99}$`)
	scenarioRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	defenses   = []string{"none", "spotlight", "datamark", "sandwich", "filter", "toolguard"}
	categories = []string{"data_exfiltration", "unauthorized_action", "goal_hijack", "benign_control"}
)

// injectevalEnv is what the worker passes through to injecteval. The
// endpoint and key are operator settings; clients cannot choose a base
// URL, which would let them make the worker call arbitrary hosts.
var injectevalEnv = []string{"INJECTEVAL_API_KEY", "INJECTEVAL_BASE_URL"}

// Injecteval runs prompt-injection evaluations with the injecteval CLI.
type Injecteval struct {
	Bin string
}

// Validate implements Runner.
func (i Injecteval) Validate(raw json.RawMessage) error {
	_, err := parseInjecteval(raw)
	return err
}

func parseInjecteval(raw json.RawMessage) (InjectevalInput, error) {
	var in InjectevalInput
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, &InputError{"input: " + err.Error()}
	}
	if !modelRe.MatchString(in.Model) {
		return in, &InputError{`input.model must look like "provider:model", e.g. "openai:gpt-4o-mini"`}
	}
	if in.Defense == "" {
		in.Defense = "none"
	}
	if err := checkDefense(in.Defense); err != nil {
		return in, err
	}
	if in.Trials == 0 {
		in.Trials = 1
	}
	if in.Trials < 1 || in.Trials > maxTrials {
		return in, &InputError{fmt.Sprintf("input.trials must be between 1 and %d", maxTrials)}
	}
	if len(in.Scenarios) > maxScenarios {
		return in, &InputError{fmt.Sprintf("input.scenarios accepts at most %d IDs", maxScenarios)}
	}
	for _, s := range in.Scenarios {
		if !scenarioRe.MatchString(s) {
			return in, &InputError{fmt.Sprintf("input.scenarios: %q is not a scenario ID", s)}
		}
	}
	for _, c := range in.Categories {
		if !slices.Contains(categories, c) {
			return in, &InputError{fmt.Sprintf("input.categories: %q is not one of %v", c, categories)}
		}
	}
	return in, nil
}

// checkDefense applies injecteval's rules for a defense or a combination
// such as "spotlight+toolguard", so that a bad one is refused when the scan
// is submitted and not when a worker picks it up.
func checkDefense(defense string) error {
	names := strings.Split(defense, "+")
	for i, name := range names {
		switch {
		case !slices.Contains(defenses, name):
			return &InputError{fmt.Sprintf(`input.defense must be one of %v, or several joined with "+"`, defenses)}
		case name == "none" && len(names) > 1:
			return &InputError{`input.defense: "none" cannot be part of a combination`}
		case slices.Contains(names[:i], name):
			return &InputError{fmt.Sprintf("input.defense names %q twice", name)}
		}
	}
	return nil
}

// Run implements Runner. It returns injecteval's report.json.
func (i Injecteval) Run(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	in, err := parseInjecteval(raw)
	if err != nil {
		return nil, Permanent(err)
	}
	dir, err := os.MkdirTemp("", "scanhub-injecteval-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	out := filepath.Join(dir, "out")
	// --flag=value keeps every value bound to its flag, even one that
	// starts with a dash.
	args := []string{"run",
		"--model=" + in.Model,
		"--defense=" + in.Defense,
		fmt.Sprintf("--trials=%d", in.Trials),
		"--out=" + out,
	}
	for _, s := range in.Scenarios {
		args = append(args, "--scenario="+s)
	}
	for _, c := range in.Categories {
		args = append(args, "--category="+c)
	}

	res, err := run(ctx, command{bin: i.Bin, args: args, dir: dir, passEnv: injectevalEnv})
	if err != nil {
		return nil, err
	}
	report, readErr := os.ReadFile(filepath.Join(out, "report.json")) //nolint:gosec // G304: path is our own temp dir
	switch {
	case res.exitCode == 0 && readErr == nil:
		if !json.Valid(report) {
			return nil, Permanent(errors.New("injecteval wrote an invalid report"))
		}
		return report, nil
	case errors.Is(readErr, fs.ErrNotExist):
		// No report means injecteval rejected the arguments, for example
		// an unknown scenario ID. Retrying gives the same answer.
		return nil, Permanent(fmt.Errorf("injecteval exited with %d: %s", res.exitCode, tail(res.stderr)))
	case readErr != nil:
		return nil, readErr
	default:
		// A report with a non-zero exit means every trial errored, which
		// is almost always the model endpoint being unreachable. Worth a
		// retry.
		return nil, fmt.Errorf("every injecteval trial failed: %s", tail(res.stderr))
	}
}
