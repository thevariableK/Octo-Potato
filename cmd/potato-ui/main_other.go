//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "potato-ui is a Windows companion; use the potato CLI on this platform")
	os.Exit(1)
}
