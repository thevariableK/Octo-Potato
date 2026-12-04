//go:build windows

// Command potato-ui is the themed Windows companion for potato invites.
package main

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"

	invitepkg "github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/protocol"
	"github.com/thevariableK/Octo-Potato/internal/settings"
)

type fileSettingsStore struct {
	path string
}

func (s fileSettingsStore) Load() (settings.Settings, error) {
	return settings.Load(s.path)
}

func (s fileSettingsStore) Save(value settings.Settings) error {
	return settings.Save(s.path, value)
}

type protocolRegistrar struct {
	exe string
}

func (r protocolRegistrar) Register() error {
	return protocol.Register(invitepkg.Scheme, r.exe)
}

func (r protocolRegistrar) Unregister() error {
	return protocol.Unregister(invitepkg.Scheme, r.exe)
}

func (r protocolRegistrar) Holder() (string, bool, error) {
	return protocol.Holder(invitepkg.Scheme, r.exe)
}

type wailsClipboard struct {
	app *application.App
}

func (c wailsClipboard) SetText(text string) bool {
	if c.app == nil {
		return false
	}
	return c.app.Clipboard.SetText(text)
}

// wailsDialogs asks with the system's file dialogs, over the window, so
// the window waits for them.
type wailsDialogs struct {
	app    *application.App
	window *application.WebviewWindow
}

// PickProgram lists programs first: the dialog takes its default
// extension from the first filter.
func (p *wailsDialogs) PickProgram(title, name string) (string, error) {
	if p.app == nil || p.window == nil {
		return "", errors.New("there's no window to ask in")
	}
	return pickResult(p.app.Dialog.OpenFile().
		SetTitle(title).
		CanChooseFiles(true).
		AddFilter("Programs (*.exe)", "*.exe").
		AddFilter(name, name).
		AttachToWindow(p.window).
		PromptForSingleSelection())
}

func (p *wailsDialogs) SaveReport(name string) (string, error) {
	if p.app == nil || p.window == nil {
		return "", errors.New("there's no window to ask in")
	}
	return pickResult(p.app.Dialog.SaveFile().
		SetFilename(name).
		AddFilter("Text (*.txt)", "*.txt").
		AttachToWindow(p.window).
		PromptForSingleSelection())
}

func executableExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// findPotatoCLI prefers a potato executable beside potato-ui, then PATH. The
// shipped layout should keep both executables together.
func findPotatoCLI(uiExe string) string {
	if uiExe != "" {
		dir := filepath.Dir(uiExe)
		for _, name := range []string{"potato.exe", "potato"} {
			candidate := filepath.Join(dir, name)
			if executableExists(candidate) {
				return candidate
			}
		}
	}
	for _, name := range []string{"potato.exe", "potato"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return "potato"
}

func main() {
	log.SetFlags(log.Ltime)

	settingsPath, err := settings.DefaultPath()
	if err != nil {
		log.Printf("settings path unavailable: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("executable path unavailable: %v", err)
	}
	cliPath := findPotatoCLI(exe)

	var window *application.WebviewWindow
	var service *PotatoService
	presentArgs := func(args []string) {
		inviteText := protocol.InviteFromArgs(args, invitepkg.Scheme)
		if inviteText == "" || service == nil {
			return
		}
		service.PresentInvite(inviteText)
		if window != nil {
			window.Restore()
			window.Focus()
		}
	}

	app := application.New(application.Options{
		Name:        "Potato",
		Description: "Friend-hosted game tunnel companion",
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(uiAssets),
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.thevariablek.potato",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				presentArgs(data.Args)
			},
		},
	})

	// One runner starts potato and lists its shares, so both share one
	// compatibility check.
	runner := &CLIProcessRunner{Path: cliPath}
	dialogs := &wailsDialogs{app: app}
	service = NewPotatoService(Dependencies{
		Runner:    runner,
		Shares:    runner,
		Settings:  fileSettingsStore{path: settingsPath},
		Registrar: protocolRegistrar{exe: exe},
		Clipboard: wailsClipboard{app: app},
		Launches:  runner,
		Picker:    dialogs,
		Reports:   dialogs,
		EmitState: func(state UIState) {
			app.Event.Emit("potato:state", state)
		},
		EmitLog: func(entry LogEntry) {
			app.Event.Emit("potato:log", entry)
		},
	})
	app.RegisterService(application.NewService(service))

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:                      "Potato",
		Width:                      760,
		Height:                     800,
		MinWidth:                   560,
		MinHeight:                  680,
		URL:                        "/",
		DefaultContextMenuDisabled: true,
		BackgroundColour:           application.NewRGB(10, 7, 10),
	})
	dialogs.window = window

	presentArgs(os.Args[1:])
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
