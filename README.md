# DunneTurnstile

Lets several AI coding sessions take turns with one computer's cores, RAM and GPUs.

Three sessions that each start a full test suite can bring a computer to a halt. With DunneTurnstile a
session asks first: it says what a job needs and for how long, waits for its turn, runs, and makes room
for the next. You see who is running and who is waiting, and you have the last word.

It runs on macOS, Windows and Linux, as one small program without an account or a cloud service. It works
with any agent, script or person that can run a command. It is not related to Cloudflare Turnstile.

> **It is made for one owner:** one person's sessions, on that person's computers, on a local network. It needs no
> internet connection and answers nobody beyond that network. [SECURITY.md](SECURITY.md) says what it keeps out and how.
>
> **Version 0.2 is an early version.** It relies on cooperation: it can't see or stop a job that never asked.

## Install

Download it from the [latest release](https://github.com/aacloudguy/dunneturnstile/releases/latest), on the computer whose GPU,
memory or cores you want to share:

- **Mac** (macOS 13 or newer): open `DunneTurnstile-…-macos-universal.dmg` and double-click **Install DunneTurnstile**.
- **Windows** 10 or 11: run `DunneTurnstile-…-windows-x64-setup.exe`. It is not signed yet, so Windows may say *"Windows
  protected your PC"*: click **More info**, then **Run anyway**.
- **Linux**: unpack `DunneTurnstile-…-linux-x64.tar.gz` (or `arm64`) and run `./install.sh` in its folder.

On a Mac and on Windows it asks whether other devices on your home network may take turns here, such as an iPad. On Linux,
`./install.sh --lan` says yes. Each device still needs a code from you once. `SHA256SUMS` on the same page lets you check a download.

On Windows, open a new terminal after installing: those that were open don't know the `dunneturnstile` command yet. On a Mac and on Linux
it is in `~/.local/bin`. If the command is not found, see **Help** on the status page.

On a Mac and on Windows the installer opens the status page. `dunneturnstile open`, or the Windows tray icon, opens it
with your controls, and that browser then keeps them; in any other, the plain address, http://127.0.0.1:7790, is for
looking only. That address is for this computer itself; other devices use `https://`, see
[below](#sharing-on-a-network). The page has a line to put where your sessions read their instructions, such as
`CLAUDE.md` or `AGENTS.md`. It sends them to `/prompt`, which holds the rules, with this computer's own limits filled
in.

**To update**, download the new version and install it the same way; claims and settings survive. **To remove it**, open the Mac
installer again and choose **Remove**; on Windows use Settings → Apps; on Linux run `./install.sh --uninstall`. Your settings
stay.

### From source

With [Go](https://go.dev/dl/) 1.26 or newer:

    ./install.sh                                              # macOS, Linux: a service for your account
    powershell -ExecutionPolicy Bypass -File install.ps1      # Windows: a service and a tray icon

## Use

    dunneturnstile run --key web-shop --work "full test suite" --minutes 20 --cpu 4 --ram 2 -- npm test

This waits for its turn, runs the command, and releases when the command ends, even if it fails. It exits
with the command's own exit code. Use `--all` instead for the whole computer.

For a GPU, add one of these:

- `--gpu`: one GPU, whichever is free
- `--gpus 2`: two of them
- `--gpu-mem 20`: one with at least 20 GB, or that much on each with `--gpus`

The job is told which GPUs it got in `DUNNETURNSTILE_GPUS`. With NVIDIA cards `CUDA_VISIBLE_DEVICES` is set as well, so
a CUDA program sees only its own.

For work that isn't one command there are `claim`, `watch`, `extend` and `release`. `resize` gives back part of a claim
while the job goes on, such as `resize --key web-shop --ram 4` when it held 8 GB. `dunneturnstile help`
lists everything.

## You decide

On the status page (opened with `dunneturnstile open`), in the Windows tray or with `dunneturnstile owner`, you can:

- **move** a waiting job up, down or to the front (in the tray only to the front);
- **start** a waiting job now, beside whatever is running;
- **stop** a running job, if it was started with `run` or its session runs `watch`;
- **take a claim away** without stopping the job.

To help you choose, sessions post what a job is for, what waits for it, and what a stop would lose. Every
session your decision touches is told, with your reason if you gave one. One you stop gets exit code 5, and its rules say
that this is a decision to report, not a failure to retry.

These controls need a key that only your account can read (on Windows, administrators can too), `owner.key` in the
settings folder. The command and the tray icon find it by themselves, so you never handle it. Sessions and other
programs on the computer can look, claim and release without it, but not decide for you.

## How turns are decided

First come, first served, within the cores and RAM you share out. Each GPU goes to one claim at a time, the smallest that
will do. A later
claim may go first only if, by the estimates, that doesn't delay the first in line. A claim must also fit
in the memory that is really free. On a computer with an NVIDIA GPU, a GPU also stays free of claims while you
play a Steam game on it.

A claim made with `run` lasts as long as its job. Any other expires at twice its estimate.

## Settings

`config.json` is written at the first start, with values that suit the computer. Restart the service after
a change. It is in:

- macOS: `~/Library/Application Support/DunneTurnstile`
- Linux: `~/.config/dunneturnstile`
- Windows: `C:\ProgramData\DunneTurnstile`

| Setting | Meaning |
|---|---|
| `cores`, `ram_budget_gb` | What claims may share. Default: all cores, half the RAM. |
| `min_free_gb` | RAM that must stay really free. |
| `when_memory_short` | For a job that would run alone: `wait` for free memory, or start and `warn`. |
| `gpus` | `"auto"` finds NVIDIA cards and the GPU of an Apple silicon Mac. For others, or to keep a card for yourself, list what claims may have: `[{"index": 1, "name": "RTX 4090", "memory_gb": 24}]`. `[]` means none. |
| `local_first`, `local_stops_remote` | Put this computer's own jobs first, below. Default: off. |
| `owner_check`, `owner_programs` | Hold GPU claims while you use the GPU: Steam games, and programs you name. |
| `listen`, `allow_from`, `names`, `hosts` | Sharing on a network, below. |

To replace the rules for the sessions, put your own `prompt.md` in the same folder.

## In your own program

An app that does heavy work itself can take turns through the service's web API:
[docs/IN_YOUR_PROGRAM.md](docs/IN_YOUR_PROGRAM.md), which the service also shows at `/guide`. If a computer asks for a token the app doesn't have, the app should
stop and ask for a code, never go ahead without a turn.

### Let Claude do it

[skills/add-dunneturnstile](skills/add-dunneturnstile/SKILL.md) is a skill that adds this to an app, new or existing, or
upgrades an app that takes turns already: the turns, the setup with a code, the messages and the tests. To have it in all
your projects in Claude Code, run this in the DunneTurnstile folder:

    mkdir -p ~/.claude/skills && cp -R skills/add-dunneturnstile ~/.claude/skills/

Then open your app's project and ask: *"Add DunneTurnstile to this app."* Without installing anything, or with another
assistant, say: *"Fetch http://127.0.0.1:7790/skill with curl and follow it to add DunneTurnstile to this app."*

## Sharing on a network

By default only the computer itself can reach the service. To let other devices on your local network take turns, such
as an iPad that uses this computer's Ollama:

1. Run the installer again and answer **Yes**. On Linux, run `./install.sh --lan`.

   It sets `listen`. On Windows it also opens the firewall to your local network. To let in just some
   computers there, run `install.ps1 -From 192.0.2.10,192.0.2.11` from the source instead; later updates with the setup
   keep that. `install.ps1` itself needs `-Lan`, `-From` or `-Keep` each time, or it closes the firewall. On Linux, open TCP port 7790 yourself if
   you use a firewall.
2. Open the status page with `dunneturnstile open` and choose what you want to add and click **Add a device**, or run `dunneturnstile pair`. You get a
   12-digit code that works once, for 10 minutes. Tick the box, or add `--controls`, if that device may use your controls too.
3. On the device:
   - **An app that knows DunneTurnstile**, such as DunneLearn: enter the code in the app.
   - **Another computer with the `dunneturnstile` command**: `dunneturnstile join 192.0.2.10`, with this computer's
     address, and enter the code. The status page shows the command with its full path, for a Mac, Windows or Linux. From then on,
     `--url https://192.0.2.10:7790`, or `DUNNETURNSTILE_URL` with that address, is all it needs.
   - **A browser**: open `https://192.0.2.10:7790`. It warns that it can't check the certificate; see
     [SECURITY.md](SECURITY.md) before you go on. Then enter the code.

On this computer itself the address is `http://127.0.0.1:7790`. Other devices are answered over HTTPS only, and only
from your local network. Each has its own token, which it gets with the code and which nobody types. `dunneturnstile
devices`, or the status page, lists them and removes one: its token stops working at once and its claims are taken
away. A device can change only its own claims.

To let in a device that is not on the same network, such as one on a VPN, add its address or range to `allow_from` in
`config.json`: `"allow_from": ["100.64.0.0/10"]`.

The status page has these steps under **Help**, also for a device that was not added yet.

### When a device can't connect

- On the device: `dunneturnstile doctor 192.0.2.10` goes through it step by step and says what to do.
- On this computer: `dunneturnstile devices`, or the status page under **Turned away lately**, shows who was refused
  and why: plain HTTP from an app that must be updated, a token from a device that was removed, an address that is not on
  the local network, a wrong code.
- `dunneturnstile fingerprint` shows this computer's certificate, to compare with what a device saw.

### Coming from 0.1

Version 0.2 changed how other devices connect. `token`, `owner_token` and `allow_open_lan` in `config.json` no longer
do anything and can be deleted. Add every other device again with a code, update apps that take turns (the
[skill](skills/add-dunneturnstile/SKILL.md) does that), and where your sessions' instructions say
`curl http://192.0.2.10:7790/prompt`, write `dunneturnstile prompt --url https://192.0.2.10:7790`.
Nothing changes for sessions on the computer itself.

### Your own jobs first

If other computers use this one, two settings in its `config.json` keep it yours: for example when your
laptop borrows your desktop's GPU. Each computer has its own settings, and
they can't be changed from another one.

- `"local_first": true`: jobs started on this computer go ahead of all waiting jobs from other computers.
- `"local_stops_remote": true` as well: if a local job still lacks the room, running remote jobs are stopped
  for it. Only as many as it needs, the newest first, and none if the local job couldn't start anyway.

The other session is told at once which job needed the room, and gets exit code 5. If it doesn't stop within
a minute, its claim is taken away, and your job is warned that something may still be running. Unfinished
work may be lost. A remote job that you started by hand with **start** is left alone.

A job started here over ssh counts as remote. The client reports that itself, so it is a courtesy, not a lock.

## One owner

DunneTurnstile is meant for the computers and AI sessions of a single owner. Sessions on one computer are not kept
apart from each other. It never sees or passes on an AI account; how you may use yours is up to your
provider's terms.

## Known limits

- It can't see a job that never claimed, or hold one to what it claimed.
- A GPU goes to one claim as a whole. It is not split by memory, and NVIDIA's MIG partitions are not known.
- Only CUDA programs are kept to their GPUs. Others must read `DUNNETURNSTILE_GPUS` themselves.
- Games are noticed only on NVIDIA cards, on Windows and Linux.
- If a client is killed, Windows ends its job. On macOS and Linux the job goes on and keeps its claim.
- On macOS it runs only while you are logged in; on Linux too, unless you enable lingering.
- A browser on another device can't check this computer's certificate by itself, and warns first.
- The Windows programs are not signed. The Mac ones are, and Apple has checked them.

## Licence

[MIT](LICENSE), by [Dunne, Corp.](https://www.dunnecorp.com) Other people's work in it is listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
