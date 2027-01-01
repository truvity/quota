//go:build !linux

package service_test

import "os/exec"

// tied does nothing where the kernel cannot end a child with its parent.
func tied(*exec.Cmd) {}
