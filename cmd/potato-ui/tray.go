package main

import (
	"fmt"
	"strings"

	"github.com/thevariableK/Octo-Potato/internal/potatoicon"
)

// The window keeps an icon in the notification area. While a share or a
// join runs, minimizing the window hides it there, out of the taskbar;
// the icon brings it back, and says what runs.

// runsInBackground says whether a share or a join runs, which minimizing
// the window should keep out of the way rather than in the taskbar.
func runsInBackground(st UIState) bool {
	return running(st.Host.Phase) || running(st.Join.Phase)
}

func running(phase string) bool {
	switch phase {
	case PhaseStarting, PhaseReady, PhaseStopping:
		return true
	}
	return false
}

// trayTooltip says what runs, without invites, names or addresses. It
// is short; Wails cuts it to what Windows keeps.
func trayTooltip(st UIState) string {
	var parts []string
	switch st.Host.Phase {
	case PhaseStarting:
		parts = append(parts, "starting to host")
	case PhaseReady:
		host := "hosting"
		if n := len(st.PendingFriends); n == 1 {
			host += ", a friend waiting to join"
		} else if n > 1 {
			host += fmt.Sprintf(", %d friends waiting to join", n)
		}
		parts = append(parts, host)
	case PhaseStopping:
		parts = append(parts, "stopping the share")
	case PhaseError:
		parts = append(parts, "hosting stopped")
	}
	switch st.Join.Phase {
	case PhaseStarting:
		parts = append(parts, "joining")
	case PhaseReady:
		parts = append(parts, "joined")
	case PhaseStopping:
		parts = append(parts, "leaving")
	case PhaseError:
		parts = append(parts, "joining stopped")
	}
	if len(parts) == 0 {
		return "Potato"
	}
	return "Potato: " + strings.Join(parts, "; ")
}

// trayIcon is the tray icon: potato's own, at the size Windows asks for
// in the notification area.
func trayIcon() []byte {
	b, err := potatoicon.PNG(32)
	if err != nil {
		return nil // Wails then shows its own icon
	}
	return b
}
