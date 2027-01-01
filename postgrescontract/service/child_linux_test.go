package service_test

import (
	"os/exec"
	"syscall"
)

// tied makes the child end when the test process does, however it ends: a run that is cut off by its time limit runs no cleanup,
// and a driver left behind keeps its connections to the database.
func tied(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL} }
