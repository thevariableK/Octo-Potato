# Windows Invite UI Design

## Goal

Make Potato invites feel one-click without hiding risk or weakening the CLI's trust model. A friend can click a `potato://join/...` link, inspect it in a themed confirmation window, then explicitly start joining. A host can start hosting, copy the invite, approve or deny pending friends, and watch tunnel output without reading a terminal.

## Architecture

`potato-ui` is a Go/Wails v3 desktop companion. It intentionally does **not** re-implement tunnel orchestration. Instead, it supervises the current `potato.exe` CLI as a child process:

- the CLI remains the single implementation of host identity persistence and recovery, friend approval persistence, tunnel health and reconnection, launcher setup, safe bind/target validation, and UDP hardening;
- the UI owns presentation, confirmation-first invite handling, theme persistence, clipboard actions, and process lifecycle;
- host approval commands are sent to the child process standard input, using the same command language as the CLI console;
- closing the UI stops the child processes and waits for them to end, so no tunnel keeps running without a window;
- the child processes sit in a Windows job object that ends them if the UI itself crashes or is killed.

The preferred shipped layout keeps `potato.exe` and `potato-ui.exe` beside each other. The UI also falls back to finding `potato` on `PATH`. Before each host or join start it runs `potato version -json` and refuses a CLI that is too old to answer or to emit the event schema the UI reads, reports in a newer format, or was built with a different app catalog (the two would disagree about what an invite means). The message says which program to update. A CLI that passed isn't asked again until its file changes.

## User flows

### Host

1. Open `potato-ui` and select Host.
2. Press Start Hosting.
3. The UI starts `potato host -copy=false` and extracts the displayed invite. That is the default identity; once `potato share adopt` has moved it into a saved share, the CLI refuses this start (code `identity-adopted`) and the UI shows why, until the companion can start saved shares.
4. Copy Invite copies the invite only when requested.
5. Pending friend requests are parsed from the CLI output and shown with Allow and Deny actions. When the CLI stops announcing requests (it limits how many it prints per minute), the UI asks it for `list` and adds the pending friends from the reply.
6. The host command box can send console commands such as `list`, `allow <id> [name]`, or `kick <id>`.

### Join

1. A friend clicks a `potato://` link or pastes an invite.
2. The UI fills the Join screen but never starts networking automatically. Under the invite box it shows what joining that exact text will do: the host ID (the host's window shows the same one), the app, the local ports, the next step and any notes. These come from the same plan `potato link` previews and `potato join` follows (package `internal/joinplan`). The preview follows every edit of the box, and Join stays disabled until the box's current text has been previewed, so a pasted invite is never joined unseen. The "link received" badge shows only while the box holds the clicked link. An invite that can't be joined (an app-tagged invite whose ports were lost, or one sharing no ports) says why and leaves Join disabled.
3. Pressing Join Server starts `potato join -- <invite>`.
4. Once the CLI reports forwarding, the UI shows the address to use and can copy it, headed by what it is for: the SPT launcher address for Fika and older untagged invites, a browser address for Jellyfin, the game's address for Factorio, or plain protocol-labeled addresses for custom ports and apps this build doesn't know.
5. Reconnect, approval-wait, and path-change messages remain visible in the signal log.
6. A link clicked while a join is running is ignored, so it cannot disturb the live session.

## Themes

- `ditherfield`: Ditherfield Sunset (default)
- `ember`: Ember Glass
- `dark`: Dark Glass
- `retro95`: Retro 95

The selection is persisted in the user config directory by `internal/settings`.

## Safety boundaries

- Clicking a link is confirmation-only; it never joins automatically.
- The invite remains labeled as a bearer secret. It appears only in the invite panel: the signal log shows `potato://join/[hidden]` in its place.
- Host approval stays enabled by default. The UI does not pass `-open`.
- The UI does not bypass CLI validation or alter launcher/key/approval files itself.
- The CLI and the UI register `potato://` through one package (`internal/protocol`), so each recognizes the other's handler. When the links open something else, the window names it and its button reads **Switch to this window**, so replacing the console handler is a stated choice. `potato install` switches back.
- `potato uninstall` leaves the UI's handler in place and says to use Disable in the window.
- Disable removes the registration only while it still points at this `potato-ui.exe`. A handler that `potato install` or another program has registered since is left in place, and the window reports that it no longer holds the links.
- When the CLI exits with an error, the status shows its last output line, which carries the CLI's own explanation.
