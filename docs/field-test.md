# Field tests

The automated tests show the tunnel forwards TCP and UDP and that approval, reconnects and launcher setup work. They don't show that **friends can actually use an app** across two home networks. These checklists do, and their results go in the README's compatibility table. See [project-review.md](project-review.md#run-a-raid-across-two-home-networks).

Every test has the same shape: two PCs on **different networks**, a session of real use, a pause, then more use, recording the connection path and any drops. Two apps have checklists so far:

1. **[Jellyfin through the window](#jellyfin-through-the-window)**. It's short, needs no game, and tests the companion window from invite to approval. Run it first: it checks both setups before a long session.
2. **[A Fika raid](#fika-raid)**, potato's first game target, from a terminal. Other apps, such as Factorio, don't have a checklist yet: follow the same shape and save the window's field-test report from each side.

Testers start with [testers.md](testers.md): how to get the build and check it, what Windows asks, and what to send back.

## Jellyfin through the window

Jellyfin is a media server watched in a web browser, over one TCP port (8096). Both sides use the companion window, `potato-ui.exe`.

### Jellyfin: before you start

**Host PC:**

1. Install the Jellyfin server and finish its setup wizard.
2. Make a Jellyfin user for the friend (Dashboard, Users).
3. Check that `http://localhost:8096` opens in the host's own browser.
4. Put `potato.exe` and `potato-ui.exe` in one folder and start `potato-ui.exe`.

**Friend PC:**

1. Put both files in one folder and start `potato-ui.exe`.
2. Under **One-click invites**, press **Enable** (it reads **Switch to this window** if another program holds `potato://` links), so a clicked link opens the window.
3. Don't run a Jellyfin server on this PC during the test: potato needs its port, 8096.

**Both:** don't close the window (×) during the test: that stops the share or the join. Minimize it instead.

### Jellyfin: record

Copy this table into the results and fill it in. Most rows come from the window.

| Item | Value |
|---|---|
| Date, testers | |
| Builds: the report's `Window` and `potato.exe` lines | |
| Jellyfin server version; the friend's browser | |
| Host network type (home router, CGNAT, …) | |
| Friend network type | |
| How the invite reached the friend's window | clicked link / pasted |
| Windows notification on the host (window minimized) | shown and clicked / not shown |
| Path at connection (the friend's **Connection** row) | direct / relayed |
| Path and ping during playback | |
| Time from the host's **Allow** to Jellyfin's sign-in page | |
| Playback: quality, and any stalls | |
| After the host restart (step 6) | recovered / had to rejoin / failed |

### Jellyfin: steps

If a step fails, note which one, save a report from both windows (step 7), and stop there.

1. **Share.** Host, in **Host**:
   1. Press **New share…**, give the share a name (for example `jellyfin-test`), pick **Jellyfin**, and press **Create and start**. (On a PC that has never hosted with potato, **Start hosting** opens New share too.)
   2. The share goes online with its invite. Press **Copy invite** and send the invite to the friend privately.
2. **Open the invite.** The friend clicks the link. The window opens on **Join invite** (or its taskbar button flashes), with the invite in the box and a "link received" badge.
   - If the chat app doesn't make the link clickable, paste it into the box instead, and record that.
   - Under the box, check the preview: **App** says Jellyfin, **Then** says to open `http://127.0.0.1:8096/`, and **Host ID** matches the one in the host's **Signal log** (`Your host ID is …`). The **TCP** box lower down shows 8096.
3. **Join and approve.**
   - **Host:** minimize the window now. It goes to the notification area.
   - **Friend:** press **Join server**. While the host hasn't let you in yet, the status shows your ID; send it to the host.
   - **Host:** a Windows notification says *A friend is waiting to join*. Click it to bring the window back. Under **Friend approvals**, check that the ID matches the friend's, then press **Allow**.
4. **Open Jellyfin.** The friend's window shows a **Browser address**, `http://127.0.0.1:8096/`. Press **Copy address**, open it in a browser, and sign in with the user the host made.
5. **Watch.** Play a video for at least 10 minutes, and skip around in it a few times.
   - **Friend:** record the path and ping from the **Connection** row under the status, at the start and during playback. It appears about 15 seconds after joining and reads like "direct, 23 ms".
   - **Host:** **Friends of this share** lists the friend with their path and traffic.
6. **Host restart.**
   - **Host:** press **Stop**, wait a minute, then **Start hosting** the same share.
   - **Friend:** within about 30 seconds the status says *connection lost*. Once the host is back it says *forwarding* again, without you pressing anything, and the **Signal log** shows *reconnected to the host*. Reload the Jellyfin page and play again.
7. **Stop and report.** The friend presses **Stop**. Both save a report: **Signal log**, **Save field-test report…** ([testers.md](testers.md#6-send-the-results)).

Optional window checks, once each:

- **Friend:** while joined, click the same invite again. The window should come forward and ignore it, and the join should keep running.
- **Host:** in a newly started window, start hosting and minimize the window. It should go to the notification area instead of the taskbar, with a notification saying so (shown once each time the window starts); clicking the tray icon brings it back.

### Jellyfin: reading the results

- **Sign-in page loads, but playback stalls:** compare the stall with the path. A relayed path may not keep up with a high bitrate; note the quality setting in the player. Jellyfin may also transcode on the host, which needs a fast enough host PC.
- **Join refused: *A port this invite needs is in use*:** something on the friend's PC already uses port 8096, most likely a Jellyfin server (check the notification area and Windows Services).
- **No notification on the host:** notifications show only while the window is minimized or behind another window. Otherwise, check Windows' notification settings for Potato, and Do not disturb. The request still shows in the window.

## Fika raid

This is the checklist for potato's **first game target**, SPT/Tushonka with Fika. The friend joins from a terminal, which logs UDP details the window doesn't show.

### Setup

You need two PCs on **different networks**, for example one at home and one at a friend's or on a phone hotspot. Both use the same `potato.exe` ([testers.md](testers.md) says how to get and check it).

**Host PC** (runs the SPT server and Fika-Headless):

1. Start the SPT server with the Fika server mod, then Fika-Headless.
2. Set the headless client's raid address. In the **headless client's** BepInEx config, `BepInEx\config\com.fika.core.cfg` (the copy belonging to the headless install), section `[Network]`, set:
   ```ini
   Force IP = 127.0.0.1
   ```
   The headless client then advertises 127.0.0.1 first. Each friend's potato listens there and forwards to the host. Don't confuse this with the headless *launch script's* `forceIp`, which sets the backend URL the headless client starts with, not the raid address.
   - Source: Fika's [`FikaConfig.cs`](https://github.com/project-fika/Fika-Plugin/blob/main/Fika.Core/FikaConfig.cs) (`Network` / `Force IP`), and the Fika wiki's [raid connection guide](https://github.com/project-fika/gitbook-wiki/blob/main/faqandguides/advanced-how-fika-establishes-raid-connections.md).
3. Run `potato host -app fika` and send the friend the invite. Approve them in the console when asked (`allow <id>`).

**Friend PC:**

1. Put `potato.exe` in the SPT folder.
2. Close the SPT launcher. For the test, join from a terminal rather than by clicking the link, so potato logs a UDP summary every minute (step 5 relies on it):
   ```powershell
   .\potato.exe join -udp-stats "potato://join/..."
   ```
3. Open the launcher, pick `potato: friend <host ID>`, and log in.

Both potato windows start with a `potato <version>` line, and `potato version` prints it too. Use it for the "potato version" row below.

### Record

Copy this table into the results and fill it in.

| Item | Value |
|---|---|
| Date, testers | |
| potato version (`potato version`) | |
| SPT/Tushonka version | |
| Fika plugin / server / headless versions | |
| Host network type (home router, CGNAT, …) | |
| Friend network type | |
| Launcher address used | e.g. `127.0.0.1:6969` |
| Path at connection (`connection: …` line) | direct / relayed |
| Path at raid entry | |
| Path at any stall | |
| Latency reported by potato | |
| Join duration (click → in raid) | |
| Drop summaries, friend (`udp …` lines) | |
| Oversize lines, host | |

### Steps

Note the first step that fails, and copy the relevant lines from both potato windows.

1. **Log in.** The friend logs in through the launcher entry.
2. **Join a raid.** The headless client hosts it; the friend loads in.
   - If login works but joining stalls, look in the friend's `Player.log` for the first address Fika tried. It should be `127.0.0.1:<UDP port>`, where the friend's potato listens.
   - Then check that the headless client accepts traffic on the host's UDP port.
3. **Play and extract**, with at least a few minutes in raid.
4. **Short menu pause.** Wait about 2 minutes in the menus, then join a second raid.
5. **Long menu pause.** Wait at least **16 minutes** in the menus (potato's UDP idle timeout is 15 minutes on both ends), then join another raid.
   - This only counts as an idle-expiry test if the UDP flow was quiet throughout. With `-udp-stats`, the friend's potato logs every minute: quiet minutes read `udp 25565, last minute: idle (no packets either way)`, and minutes with traffic show `sent N, received M`.
   - Count it as an expiry test only if every minute of the pause was idle. If any minute shows traffic (e.g. Fika keepalives), record a "menu resume" result instead.
6. **Relayed path**, if you can get one, for example with one side on a strict NAT or mobile hotspot. Repeat steps 1–3. If you never saw `relayed via …` during play, mark the relayed path **untested**.
7. **Host restart** (optional). Restart `potato host` between raids. The friend's potato should log `lost` and then `reconnected`, and the next raid should join without restarting anything.

### Interpreting results

- **Direct vs relayed:** tailcat starts on its relay (DERP) and may switch to a direct path later. A relayed line at startup alone doesn't classify the raid; use the path recorded *during* play.
- **`dropped … too big`:** a packet over 1232 bytes. Fika's default (1024) should never cause this, so if it appears, record the Fika settings.
- **`tunnel unavailable` / `lost`:** the host went away or the path broke. Note what happened on the host at that moment.
