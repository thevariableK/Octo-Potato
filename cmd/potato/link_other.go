//go:build !windows

package main

import "errors"

var errLinkUnsupported = errors.New("one-click links are only supported on Windows so far; use `potato join <invite>`")

func installLinkHandler(string) error { return errLinkUnsupported }

func uninstallLinkHandler() error { return errLinkUnsupported }

func copyToClipboard(string) error { return errors.ErrUnsupported }
