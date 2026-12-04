package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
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

// maxTrayTip is how long a tray tooltip may be; Windows keeps 127
// characters.
const maxTrayTip = 127

// trayTooltip says what runs, without invites, names or addresses.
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
	tip := "Potato: " + strings.Join(parts, "; ")
	if r := []rune(tip); len(r) > maxTrayTip {
		tip = string(r[:maxTrayTip])
	}
	return tip
}

// trayIcon draws the tray icon: a potato, so no image file ships.
func trayIcon() []byte {
	const size = 32
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	skin := color.RGBA{0xc8, 0x8f, 0x4e, 0xff}
	edge := color.RGBA{0x6b, 0x43, 0x1c, 0xff}
	eye := color.RGBA{0x7a, 0x50, 0x26, 0xff}
	// A tilted ellipse, its edge two pixels wide.
	cx, cy, a, b := 15.5, 15.5, 14.5, 10.5
	sin, cos := math.Sincos(-math.Pi / 7)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			u, v := dx*cos+dy*sin, -dx*sin+dy*cos
			d := math.Sqrt(u*u/(a*a) + v*v/(b*b))
			switch {
			case d <= 0.86:
				img.SetRGBA(x, y, skin)
			case d <= 1:
				img.SetRGBA(x, y, edge)
			}
		}
	}
	for _, p := range [][2]int{{10, 12}, {19, 10}, {15, 18}, {22, 17}} {
		img.SetRGBA(p[0], p[1], eye)
		img.SetRGBA(p[0]+1, p[1], eye)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil // Wails then shows its own icon
	}
	return buf.Bytes()
}
