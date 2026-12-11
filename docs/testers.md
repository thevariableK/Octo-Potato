# Testing potato: a page for testers

Thanks for helping test potato. potato lets a friend reach a server on someone's PC, such as a game or a media server, without router setup. A test needs two people on **different networks**, for example two homes, or one home and a phone hotspot:

- the **host** runs the server;
- the **friend** connects to it.

Whoever runs the test tells you three things: which build to use (a pre-release, such as `v0.1.0-rc.1`, or a commit, such as `f1b285b`), which test you're doing, and where to send the results. The tests themselves are in [field-test.md](field-test.md).

## 1. Get the build

You need `potato.exe` and `potato-ui.exe` in one folder, with their `.sha256` files.

- **A pre-release:** on the [Releases page](https://github.com/thevariableK/Octo-Potato/releases), open the one you were given (it's marked **Pre-release**). Under **Assets**, download the four files into a new, empty folder. You don't need a GitHub account.
- **A commit:**
  1. Open the [list of builds](https://github.com/thevariableK/Octo-Potato/actions/workflows/ci.yml?query=branch%3Amain) and open the run whose commit you were given.
  2. Under **Artifacts**, download `potato-windows-amd64`. You must be signed in to GitHub.
  3. Extract the zip into a new, empty folder.
- **If someone sends you the files instead:** ask them for each file's hash, the first word of its `.sha256` file, through a different channel from the files.

## 2. Expect these Windows prompts

The files aren't code-signed, so Windows may get in the way the first time:

- **"Windows protected your PC"** (SmartScreen), when you open `potato-ui.exe`: choose **More info**, then **Run anyway**. Do this only once the hashes match (step 3).
- **Smart App Control** (Windows 11) may block the files outright, with no way to run them. If it does, tell whoever runs the test; don't turn it off just for this.
- **Windows Firewall** may ask whether potato may use networks. potato works either way, through its relay if needed, but write down what you chose: it can decide whether your connection is direct or relayed.
- **Antivirus** may scan potato the first time it runs, so the first start can take a few seconds.
- **Your browser**, when you click an invite link in it (in web mail or a chat website, for example), asks whether to open the link with Potato. Allow it.

## 3. Check the files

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

It prints the build you were given: the pre-release's name (`potato v0.1.0-rc.1`), or `potato ci-` followed by a commit that starts with the one you were given.

## 4. Keep the invite private

The host's invite (`potato://join/…`) works like a password: anyone who has it can ask to join. The host still approves each friend, but send the invite only to the friend testing with you, never in a public channel.

## 5. Run the test

Follow your test in [field-test.md](field-test.md):

- **Connection test** (quick check before any app): host presses **Test connection** (`.\potato.exe host -selftest`) and shares the invite; friend joins and presses **Run connection test** (`.\potato.exe join -test <invite>`) or opens the forwarded `http://127.0.0.1:<port>/` page to check that TCP and UDP traffic gets across. The host approves the friend as usual; nothing is saved.
- **Jellyfin**, in the potato window. This test is short, and you should do it first: it checks your setup before a long game session.
- **Fika raid**, in a terminal.

If a step fails, note which one, save the results at that point (step 6), and stop there unless whoever runs the test says to go on.

## 6. Send the results

What to send depends on where you ran the test:

- **Window:** open **Signal log** at the bottom and press **Save field-test report…**.
  - Fill in the five questions at the top of the file.
  - The report hides invites, IDs, IP addresses, and your user and PC names. It **doesn't** hide names you gave friends or shares. Read the whole file before you send it.
- **Terminal:** copy the text from the terminal window running potato. Nothing in it is hidden, so before you share it:
  - remove any invite (`potato://join/…`);
  - replace IP addresses with `[address]`. For example, the `connection: direct to …` line shows the other side's public address;
  - replace your Windows user name in folder paths (`C:\Users\<name>\…`) with `[user]`.
- **Both:** send the filled-in results table from your test in [field-test.md](field-test.md).

## 7. Clean up afterwards

- **Window:** if you enabled **One-click invites**, press **Disable**.
  - The window also registers itself with Windows for notifications, in your user's registry. Deleting the folder leaves those entries behind; they do nothing without the program.
- **Fika friends:** remove potato's servers from the SPT launcher, with the launcher closed. Either press **Remove potato's servers** on the window's Join screen (it shows when `potato-ui.exe` sits beside the `potato.exe` in the SPT folder), or run `.\potato.exe launcher remove` in the SPT folder.
- **Jellyfin hosts:** the share made for the test keeps its identity and approved friends. To delete it, stop it and press **Remove…** on its row in **Shares**, type its name, and press **Remove for good**. Or keep it for the next test.
- **Everyone:** potato keeps its identities, approved friends and settings in `%APPDATA%\potato`. Delete that folder only if you won't test again: a host who deletes it gets a new invite, and friends need approving again.
