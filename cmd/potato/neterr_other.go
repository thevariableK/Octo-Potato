//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// addrInUse reports whether err is "address already in use".
func addrInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

// connRefused reports whether err is "connection refused": nothing listens
// on that port.
func connRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
