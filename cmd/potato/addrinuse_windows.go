package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// addrInUse reports whether err is "address already in use".
func addrInUse(err error) bool { return errors.Is(err, windows.WSAEADDRINUSE) }
