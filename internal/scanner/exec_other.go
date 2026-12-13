//go:build !unix

package scanner

import "os/exec"

func configureProcess(*exec.Cmd) {}
