# Windows Invite UI Design

## Goal

Make Potato invites feel one-click without hiding risk or weakening the CLI's trust model. A friend can click a `potato://join/...` link, inspect it in a themed confirmation window, then explicitly start joining. A host can start hosting, copy the invite, approve or deny pending friends, and watch tunnel output without reading a terminal.

## Architecture

`potato-ui` is a Go/Wails v3 desktop companion. It intentionally does **not** re-implement tunnel orchestration. Instead, it supervises the current `potato.exe` CLI as a child process:

- the CLI remains the single implementation of host identity persistence and recovery, friend approval persistence, tunnel health and reconnection, launcher setup, safe bind/target validation, and UDP hardening;
- the UI owns presentation, confirmation-first invite handling, theme persistence, clipboard actions, and process lifecycle;
- the UI runs the CLI with `-events json` and follows its event stream (package `internal/stream`, which both programs build from): the invite, guest lists, port checks and connection state come from events on stdout, never from parsing log text. Only stderr reaches the visible log; stdout holds the invite and never does. The first event must be a `hello` that passes the same check as `potato version -json`, and a line the UI can't read ends the run, since it could no longer tell what the CLI is doing;
- host approval commands go to the child's standard input in the CLI console's command language, each with an ID; the CLI answers each with an `ack` event, so Allow, Deny and typed commands report whether they worked (and why not) when the call returns, and the console's reply goes to the log. A command the CLI never read, because it stopped first, fails as such; one unanswered for 30 seconds fails too;
- Stop closes the child's standard input, which the CLI takes as a request to stop: it closes its tunnel, releases its share and ends its stream. A child still running 3 seconds later is killed. Closing the UI stops the child processes the same way and waits for them to end, so no tunnel keeps running without a window;
- every host or join process the UI starts is a session with its own token. Its events, exit and command answers only update that session, and Stop, Allow, Deny and host commands name the session the window showed, so a click that lands after it ended does nothing to the next one (which may be another share, with other friends). The host and join status show the session's number, and the lines potato writes, with the replies to host commands, carry it in the signal log as `host #3` or `join #4` (the window's own messages don't);
- the child processes sit in a Windows job object that ends them if the UI itself crashes or is killed.

The preferred shipped layout keeps `potato.exe` and `potato-ui.exe` beside each other. The UI also falls back to finding `potato` on `PATH`. Before each host or join start it runs `potato version -json` and refuses a CLI that is too old to answer or to emit the event schema the UI reads, reports in a newer format, or was built with a different app catalog (the two would disagree about what an invite means). The message says which program to update. A CLI that passed isn't asked again until its file changes.

## User flows

### Host

1. Open `potato-ui` and select Host.
2. Pick what to host in the Shares panel. It lists the default identity (plain `potato host`: "nothing chosen yet" before its first start, and where it moved after `potato share adopt`) and every saved share from `potato shares -json`: what each shares, whether it is running, and how many friends it has approved. A share whose record can't be read names the file. The list is read when the window opens, when a share goes online or stops, and on Refresh. Its output holds home-folder paths, so it is never copied to the log; neither is an error listing it. **Use** picks a share while nothing is hosted, and the TCP, UDP and Target details show what it shares. **New share…** names a share and picks an app from the catalog (the window's catalog is the CLI's: the compatibility check requires it); Create and start runs `potato host -share <name> -app <id>`, which gives it its own identity, invite and guest list. **Custom ports…** instead asks for TCP and UDP ports (either may be empty, not both) and, if the server runs on another machine, its IP address, and runs `potato host -share <name> -app custom -tcp=<ports> -udp=<ports>` (with `-target=<address>`); friends get plain addresses for them. The window checks the ports and address (an IP address without an interface zone) before starting, and passes them again until the list shows potato has recorded the share; from then on the share's record, which a terminal may change, says what it serves. **Remove…** on a saved share asks for its name, as `potato share remove` does, then removes it for good: its identity, so its invites stop working, and its guest list. **Move into a share…** on the default identity runs `potato share adopt <name>`, which moves it, with its invite and approved friends, into a new saved share that the window then hosts. If a move was interrupted, the panel says so and **Finish the move** runs it again, which finishes or undoes it. Neither is offered while anything is hosted, and Start hosting waits until one finishes. Move is offered only once the default identity has a record of what it shares, which its first start writes. Their errors, which can name files, show in the panel and not in the log. potato serves any app and doesn't guess, so while nothing is chosen, Start hosting opens New share instead of starting the default identity; if the CLI refuses with `no-service` anyway, the refusal offers **Choose what to share**. An identity from before records keeps sharing what it always did. The share Start hosting starts is remembered in `settings.json` when it is picked or goes online, and forgotten if it is no longer listed.
3. Press Start Hosting. The UI starts `potato host -events json -copy=false` (with `-share <name>` for a saved share) and takes the invite from its `hosting` event.
   - When potato refuses to start, the window shows its message and a response for the refusal's code:
     - **`audience-change`**: starting would let friends who already have access reach a service they couldn't before. The window shows the identity, what it shared before ("unknown" without a record), and what this start would share. It also shows who would reach it: in approval mode, the approved friends who keep access; for an open share, "Anyone with the existing invite can connect to the new destination unless you have blocked them". **Keep access and start** starts again with `-keep-guests=<digest>`, confirming exactly that change. If anything changed meanwhile, potato refuses again and the window shows the new change. **Create a separate share** (for a catalog app) opens the new-share form with that app picked. **Cancel** changes nothing.
     - **`identity-adopted`**: `potato share adopt` moved the default identity into a saved share. The window offers to start that share, and from then on Start Hosting starts it for as long as the window is open. If the share has since been removed, the window says to create a new share in the Shares panel.
     - **`no-service`**: nothing says what to share and the identity has no record of it. The window offers **Choose what to share**, which opens New share.
     - **`share-busy`**: another potato is hosting this share outside the window.
     - **`adopt-pending`**: moving the default identity into a share was interrupted; finish or undo it in a terminal first.
     - **`record-invalid`** and **`record-too-new`**: nothing was changed, and potato's message names the file.
     - Any other code shows potato's message.
4. Copy Invite copies the invite only when requested.
5. Pending friend requests come from the CLI's `guests` events, each a whole guest list, and are shown with Allow and Deny actions. A request answered in the console, or one the CLI didn't announce because of its rate limit, is shown as the latest list has it. While a shared TCP port doesn't accept connections, the status names it and the reason.
6. The host command box can send console commands such as `list`, `allow <id> [name]`, or `kick <id>`. Its reply, or why it failed, appears in the log; the CLI sends the guest list a command changed before answering it, so the Allow and Deny rows are current by then.

### Join

1. A friend clicks a `potato://` link or pastes an invite.
2. The UI fills the Join screen but never starts networking automatically. Under the invite box it shows what joining that exact text will do: the host ID (the host's window shows the same one), the app, the local ports, the next step and any notes. These come from the same plan `potato link` previews and `potato join` follows (package `internal/joinplan`). The preview follows every edit of the box, and Join stays disabled until the box's current text has been previewed, so a pasted invite is never joined unseen. The "link received" badge shows only while the box holds the clicked link. An invite that can't be joined (an app-tagged invite whose ports were lost, or one sharing no ports) says why and leaves Join disabled.
3. Pressing Join Server starts `potato join -events json -- <invite>`. While the host hasn't let the friend in, the status shows the friend's ID to tell them.
   - When potato refuses to join, a panel under the invite shows its message and advice for the refusal's code, while the box still holds that invite:
     - **`port-busy`**: the port it names (from the refusal's details) is taken by another program on this PC, perhaps a local server for the app or another potato join. If the server runs on this PC, the friend doesn't need to join.
     - **`port-unavailable`**: Windows won't let potato open the port. Another program may hold it for itself, it may be in a range Hyper-V, WSL or Docker reserved (`netsh int ipv4 show excludedportrange protocol=tcp`, or `protocol=udp`, lists them), or security software blocks it.
     - **`connect-failed`**: potato couldn't reach its relay network; an offline host doesn't cause this, since potato waits for one.
     - **`invite-invalid`**: the window read the invite before starting potato, so potato.exe reads invites differently, most likely because it is older: install both from the same release.
     - Any other code shows the CLI's message. **Try again** joins the same invite again, for the first three; **Dismiss**, a clicked link or the next join clears the panel. An error after forwarding started is a connection that ended, and shows in the status only.
4. Once the CLI reports forwarding, the UI shows the address to use and can copy it, headed by what it is for: the SPT launcher address for Fika and older untagged invites (with what potato did there, from the CLI's `launcher` event: added the server, waiting for the open launcher to close, or why it didn't, so the friend adds it by hand), a browser address for Jellyfin, the game's address for Factorio, or plain protocol-labeled addresses for custom ports and apps this build doesn't know.
5. For a game potato can start (Factorio today), the address panel offers **Launch Factorio** once the ports forward. The first press opens a file dialog for the game's program, which `potato launch set` keeps in the CLI's settings; **Change program…** picks another. Then the window sends `launch` to the running join and waits for its `ack`: potato starts the game connected to the forwarded address, and the panel says it is running. Closing the game, or a crash, ends the join, and the status says the game closed; **Stop** leaves the game running, and so does closing the window, since the companion's job object lets potato's game leave it. (If the window itself was started inside a job that forbids that, potato starts the game inside it and the log says so; closing the window then closes the game.) A game that can't start ends the join with **`launch-failed`**, whose panel offers **Try again**: it joins again, and once the ports forward, **Launch** starts the game or **Change program…** picks another, so a program that can't start isn't tried in a loop. The file dialog belongs to the window, cancelling it changes nothing, and a choice for a join that has since ended changes nothing on the next join's screen. Errors choosing or keeping the program can name files, so they show under the button and not in the log. The Steam build hasn't been tried: if its launcher hands the game off, potato sees the game close and ends the join, so use the address instead.
6. The status follows the connection: direct or relayed, lost while the CLI retries, and reconnected. The CLI's own messages remain visible in the signal log.
7. A link clicked while a join is running is ignored, so it cannot disturb the live session.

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
- When the CLI stops with an error, the status shows the error from its `stopped` event (or, failing that, its last log line), which carries the CLI's own explanation.
