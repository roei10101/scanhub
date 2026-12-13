// Package scanner runs the external scanners that back each scan kind.
package scanner

import (
	"context"
	"encoding/json"
	"errors"
)

// Runner executes one kind of scan.
type Runner interface {
	// Validate checks a scan input before it is accepted by the API.
	Validate(input json.RawMessage) error
	// Run executes the scan and returns its JSON result.
	Run(ctx context.Context, input json.RawMessage) (json.RawMessage, error)
}

// permanentError marks failures that a retry cannot fix.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent wraps err to tell the worker not to retry.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// IsPermanent reports whether err, or anything it wraps, is permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// InputError is returned by Validate. Its message is safe to show to
// the API client.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Registry maps a scan kind to the runner that executes it.
type Registry map[string]Runner

// NewRegistry returns the runners for every supported kind.
func NewRegistry(toolsentryBin, injectevalBin string) Registry {
	return Registry{
		"toolsentry": Toolsentry{Bin: toolsentryBin},
		"injecteval": Injecteval{Bin: injectevalBin},
	}
}
