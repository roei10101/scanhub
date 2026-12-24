package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// ToolsentryInput is the scan input for kind "toolsentry".
type ToolsentryInput struct {
	// Document is an MCP tool list in any shape toolsentry accepts: a
	// bare array, a tools/list result or a full JSON-RPC response. An
	// object may also hold the server's "instructions".
	Document json.RawMessage `json:"document"`
	// MinSeverity hides findings below low, medium or high.
	MinSeverity string `json:"min_severity,omitempty"`
	// Disable lists rule IDs or names to skip.
	Disable []string `json:"disable,omitempty"`
}

var ruleRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$`)

// Toolsentry scans MCP tool definitions with the toolsentry CLI.
type Toolsentry struct {
	Bin string
}

// Validate implements Runner.
func (t Toolsentry) Validate(raw json.RawMessage) error {
	_, err := parseToolsentry(raw)
	return err
}

func parseToolsentry(raw json.RawMessage) (ToolsentryInput, error) {
	var in ToolsentryInput
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, &InputError{"input: " + err.Error()}
	}
	doc := bytes.TrimSpace(in.Document)
	if len(doc) == 0 || (doc[0] != '{' && doc[0] != '[') {
		return in, &InputError{"input.document must be a JSON object or array with MCP tool definitions"}
	}
	switch in.MinSeverity {
	case "", "low", "medium", "high":
	default:
		return in, &InputError{"input.min_severity must be low, medium or high"}
	}
	for _, r := range in.Disable {
		// Values become a command-line flag; restrict them to the rule
		// name alphabet so nothing can be smuggled into argv.
		if !ruleRe.MatchString(r) {
			return in, &InputError{fmt.Sprintf("input.disable: %q is not a rule ID or name", r)}
		}
	}
	return in, nil
}

// Run implements Runner.
func (t Toolsentry) Run(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	in, err := parseToolsentry(raw)
	if err != nil {
		return nil, Permanent(err)
	}
	dir, err := os.MkdirTemp("", "scanhub-toolsentry-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	// -fail-on high plus a reported finding exits 1; that is a normal
	// result for us, not a failure.
	args := []string{"-format", "json", "-fail-on", "high"}
	if in.MinSeverity != "" {
		args = append(args, "-min-severity", in.MinSeverity)
	}
	if len(in.Disable) > 0 {
		args = append(args, "-disable", strings.Join(in.Disable, ","))
	}
	args = append(args, "-")

	res, err := run(ctx, command{bin: t.Bin, args: args, stdin: in.Document, dir: dir})
	if err != nil {
		return nil, err
	}
	if res.exitCode != 0 && res.exitCode != 1 {
		return nil, Permanent(fmt.Errorf("toolsentry exited with %d: %s", res.exitCode, tail(res.stderr)))
	}
	if !json.Valid(res.stdout) {
		return nil, Permanent(fmt.Errorf("toolsentry printed invalid JSON"))
	}
	return res.stdout, nil
}
