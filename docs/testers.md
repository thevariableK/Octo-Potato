# Testing potato: a page for testers

Thanks for helping test potato. potato lets a friend reach a server on someone's PC, such as a game or a media server, without router setup. A test needs two people on **different networks**, for example two homes, or one home and a phone hotspot:

- the **host** runs the server;
- the **friend** connects to it.

Whoever runs the test tells you three things: which build to use (a commit, such as `f1b285b`), which test you're doing, and where to send the results. The tests themselves are in [field-test.md](field-test.md).

## 1. Get the build

You need `potato.exe` and `potato-ui.exe` in one folder, with their `.sha256` files.

- **From GitHub:**
  1. Open the [list of builds](https://github.com/thevariableK/Octo-Potato/actions/workflows/ci.yml?query=branch%3Amain) and open the run whose commit you were given.
  2. Under **Artifacts**, download `potato-windows-amd64`. You must be signed in to GitHub.
  3. Extract the zip into a new, empty folder.
- **If someone sends you the files instead:** ask them for each file's hash, the first word of its `.sha256` file, through a different channel from the files.

## 2. Check the files

In PowerShell, in that folder:

```powershell
(Get-FileHash .\potato.exe -Algorithm SHA256).Hash.ToLower()
Get-Content .\potato.exe.sha256
```

The first line must equal the first word of the second. Check `potato-ui.exe` the same way. If either doesn't match, don't run it; tell whoever runs the test.

Then check that you have the right build:

```powershell
.\potato.exe version
```

It prints `potato ci-` followed by the commit, which must start with the one you were given.

## 3. Expect these Windows prompts

The files aren't code-signed, so Windows may get in the way the first time:

- **"Windows protected your PC"** (SmartScreen): choose **More info**, then **Run anyway**. Do this only for files whose hash matched.
- **Windows Firewall** may ask whether potato may use networks. potato works either way, through its relay if needed, but write down what you chose: it can decide whether your connection is direct or relayed.
- **Antivirus** may scan potato the first time it runs, so the first start can take a few seconds.

## 4. Keep the invite private

The host's invite (`potato://join/…`) works like a password: anyone who has it can ask to join. The host still approves each friend, but send the invite only to the friend testing with you, never in a public channel.

## 5. Run the test

Follow your test in [field-test.md](field-test.md):

- **Jellyfin**, in the potato window. This test is short, and you should do it first: it checks your setup before a long game session.
- **Fika raid**, in a terminal.

Note the first step that fails, and keep going only if the test says to.

## 6. Send the results

What to send depends on where you ran the test:

- **Window:** open **Signal log** at the bottom and press **Save field-test report…**.
  - Fill in the five questions at the top of the file.
  - The report hides invites, IDs, IP addresses, and your user and PC names. It **doesn't** hide names you gave friends or shares. Read the whole file before you send it.
- **Terminal:** copy the text from the potato window. Nothing in it is hidden, so before you share it:
  - remove any invite (`potato://join/…`);
  - replace IP addresses with `[address]`. For example, the `connection: direct to …` line shows the other side's public address.
- **Both:** send the filled-in results table from your test in [field-test.md](field-test.md).

## 7. Clean up afterwards

- **Window:** if you enabled **One-click invites**, press **Disable**.
  - The window also registers itself with Windows for notifications, in your user's registry. Deleting the folder leaves that entry behind; it does nothing without the program.
- **Fika friends:** remove potato's servers from the SPT launcher. Use the **Remove potato's servers** button in the window, or run `.\potato.exe launcher remove` with the launcher closed.
- **Hosts:** a share made for the test keeps its identity and approved friends. Run `.\potato.exe share remove <name>` to delete it, or keep it for the next test.
