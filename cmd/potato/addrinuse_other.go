//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// addrInUse reports whether err is "address already in use".
func addrInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }
