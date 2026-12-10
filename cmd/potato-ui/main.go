//go:build windows

// Command potato-ui is the themed Windows companion for potato invites.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	_ "github.com/thevariableK/Octo-Potato/internal/dllsearch"
	invitepkg "github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/potatoicon"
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

// toastService starts Windows notifications with the window. Without
// them (registering this program for toasts failed), the window still
// opens and lists waiting friends itself.
type toastService struct {
	ns    *notifications.NotificationService
	ready atomic.Bool
}

func (t *toastService) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	if err := t.ns.ServiceStartup(ctx, options); err != nil {
		// Its error may name this program's or the temporary folder's
		// path.
		log.Print("notifications unavailable")
		return nil
	}
	t.ready.Store(true)
	return nil
}

func (t *toastService) ServiceShutdown() error {
	if !t.ready.Swap(false) {
		return nil
	}
	return t.ns.ServiceShutdown()
}

// toastNotifier shows a toast unless the window is in front, where the
// news shows already. Clicking it brings the window back.
type toastNotifier struct {
	svc    *toastService
	window *application.WebviewWindow
	// seq numbers toasts; Windows doesn't replace one by its ID.
	seq atomic.Int64
}

func (n *toastNotifier) Notify(title, body string) error {
	if !n.svc.ready.Load() {
		return nil // said so at startup
	}
	if w := n.window; w != nil && w.IsFocused() && !w.IsMinimised() {
		return nil
	}
	return n.svc.ns.SendNotification(notifications.NotificationOptions{
		ID:    fmt.Sprintf("potato-%d", n.seq.Add(1)),
		Title: title,
		Body:  body,
	})
}

// trayView keeps the tray icon's tooltip with the window's state, and
// says whether a share or a join runs. The tooltip changes on its own
// goroutine: changing it waits on the window's thread, which closing the
// window holds while runs end, and the state comes from their events.
type trayView struct {
	tray *application.SystemTray
	kick chan struct{}

	mu   sync.Mutex
	seq  int64 // of the newest state seen: an older one is dropped
	runs bool
	want string
}

func newTrayView(tray *application.SystemTray) *trayView {
	t := &trayView{tray: tray, kick: make(chan struct{}, 1), want: "Potato"}
	tray.SetTooltip(t.want)
	go t.show()
	return t
}

func (t *trayView) update(state UIState) {
	tip := trayTooltip(state)
	t.mu.Lock()
	if state.Seq < t.seq {
		t.mu.Unlock()
		return
	}
	t.seq = state.Seq
	t.runs = runsInBackground(state)
	changed := tip != t.want
	t.want = tip
	t.mu.Unlock()
	if changed {
		select {
		case t.kick <- struct{}{}:
		default:
		}
	}
}

func (t *trayView) running() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.runs
}

func (t *trayView) show() {
	shown := "Potato"
	for range t.kick {
		t.mu.Lock()
		tip := t.want
		t.mu.Unlock()
		if tip != shown {
			t.tray.SetTooltip(tip)
			shown = tip
		}
	}
}

var (
	denyAll = map[application.PermissionType]application.Permission{
		application.PermissionMicrophone:    application.PermissionDeny,
		application.PermissionCamera:        application.PermissionDeny,
		application.PermissionGeolocation:   application.PermissionDeny,
		application.PermissionNotifications: application.PermissionDeny,
		application.PermissionClipboardRead: application.PermissionDeny,
	}
	// Every kind WebView2 knows of, so none is granted or asks: past
	// ClipboardRead they are multiple downloads, file access, autoplay,
	// local fonts, MIDI system-exclusive messages and window management.
	denyAllWebView2 = map[application.CoreWebView2PermissionKind]application.CoreWebView2PermissionState{
		application.CoreWebView2PermissionKindUnknownPermission: application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKindMicrophone:        application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKindCamera:            application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKindGeolocation:       application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKindNotifications:     application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKindOtherSensors:      application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKindClipboardRead:     application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKind(7):               application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKind(8):               application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKind(9):               application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKind(10):              application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKind(11):              application.CoreWebView2PermissionStateDeny,
		application.CoreWebView2PermissionKind(12):              application.CoreWebView2PermissionStateDeny,
	}
)

func executableExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// findPotatoCLI finds potato.exe beside potato-ui (the shipped layout keeps
// them together), then on PATH. Only an .exe will do: a potato.cmd or .bat
// found on PATH would run through cmd.exe, which reads the invite and other
// arguments as its own commands.
//
// PATH is searched here, not by exec.LookPath, which would also take a
// potato.exe.cmd. Without a potato.exe, the bare name is returned, and
// cliCommand refuses to run it.
func findPotatoCLI(uiExe string) string {
	const name = "potato.exe"
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if uiExe != "" {
		dirs = append([]string{filepath.Dir(uiExe)}, dirs...)
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue // the current folder, say: not a place to run from
		}
		if candidate := filepath.Join(dir, name); executableExists(candidate) {
			return candidate
		}
	}
	return name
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
	// showWindow brings the window back from the tray, the taskbar or
	// behind others, as it was: maximized stays maximized.
	showWindow := func() {
		if window != nil {
			window.Show()
			if window.IsMinimised() {
				window.UnMinimise()
			}
			window.Focus()
		}
	}
	presentArgs := func(args []string) bool {
		inviteText := protocol.InviteFromArgs(args, invitepkg.Scheme)
		if inviteText == "" || service == nil {
			return false
		}
		service.PresentInvite(inviteText)
		showWindow()
		return true
	}

	// The window's icon comes from the icon built into the executable
	// (scripts/winres, run by release and CI builds). A build without one
	// still gets this.
	windowIcon, _ := potatoicon.PNG(256)
	app := application.New(application.Options{
		Name:        "Potato",
		Description: "Friend-hosted game tunnel companion",
		Icon:        windowIcon,
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(uiAssets),
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.thevariablek.potato",
			// Starting Potato again opens the window, also from the tray.
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if !presentArgs(data.Args) {
					showWindow()
				}
			},
		},
	})

	// One runner starts potato and lists its shares, so both share one
	// compatibility check.
	runner := &CLIProcessRunner{Path: cliPath}
	dialogs := &wailsDialogs{app: app}
	toasts := &toastService{ns: notifications.New()}
	notifier := &toastNotifier{svc: toasts}
	tray := app.SystemTray.New()
	tray.SetIcon(trayIcon())
	trayMenu := application.NewMenu()
	trayMenu.Add("Open Potato").OnClick(func(*application.Context) { showWindow() })
	trayMenu.AddSeparator()
	trayMenu.Add("Quit Potato").OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(trayMenu)
	tray.OnClick(showWindow)
	view := newTrayView(tray)
	service = NewPotatoService(Dependencies{
		Runner:    runner,
		Shares:    runner,
		Settings:  fileSettingsStore{path: settingsPath},
		Registrar: protocolRegistrar{exe: exe},
		Clipboard: wailsClipboard{app: app},
		Launches:  runner,
		Picker:    dialogs,
		Reports:   dialogs,
		Launcher:  runner,
		Notifier:  notifier,
		EmitState: func(state UIState) {
			view.update(state)
			app.Event.Emit("potato:state", state)
		},
		EmitLog: func(entry LogEntry) {
			app.Event.Emit("potato:log", entry)
		},
	})
	app.RegisterService(application.NewService(service))
	app.RegisterService(application.NewService(toasts))

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:                      "Potato",
		Width:                      960,
		Height:                     700,
		MinWidth:                   560,
		MinHeight:                  620,
		URL:                        "/",
		DefaultContextMenuDisabled: true,
		BackgroundColour:           application.NewRGB(10, 7, 10),
		// The page needs no camera, microphone, location, notifications
		// or clipboard reading; without a policy Wails grants them all to
		// whatever the window shows.
		Permissions: denyAll,
		Windows: application.WindowsWindow{
			Permissions: denyAllWebView2,
		},
	})
	dialogs.window = window
	notifier.window = window
	toasts.ns.OnNotificationResponse(func(result notifications.NotificationResult) {
		if result.Error == nil {
			showWindow()
		}
	})
	// Minimized while a share or a join runs, the window leaves the
	// taskbar for the tray, saying so the first time. Without toasts to
	// say so it stays in the taskbar: Windows may keep new tray icons
	// out of sight.
	var toldTray atomic.Bool
	window.OnWindowEvent(events.Windows.WindowMinimise, func(*application.WindowEvent) {
		if !view.running() || !toasts.ready.Load() {
			return
		}
		window.Hide()
		if !toldTray.Swap(true) {
			_ = notifier.Notify("Potato is still running", "Your share or join goes on. Open it from Potato's icon in the notification area, which may be under the ^ arrow, or start Potato again.")
		}
	})

	presentArgs(os.Args[1:])
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
