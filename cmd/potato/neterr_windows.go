package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// addrInUse reports whether err is "address already in use".
func addrInUse(err error) bool { return errors.Is(err, windows.WSAEADDRINUSE) }

// connRefused reports whether err is "connection refused": nothing listens
// on that port. Windows reports WSAECONNREFUSED; syscall.ECONNREFUSED is
// a value Go invented for Windows and never matches a real dial error.
func connRefused(err error) bool { return errors.Is(err, windows.WSAECONNREFUSED) }
