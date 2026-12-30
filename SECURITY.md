# Security

DunneTurnstile keeps cooperating sessions out of each other's way. It is made for one owner's computers on a local
network, and it is built so that installing it gives nobody else a way into them.

## Reporting a problem

Please use a [private security advisory](https://github.com/aacloudguy/dunneturnstile/security/advisories/new),
not a public issue.

## What it can and can't do to a computer

It starts no commands for anyone, and it never stops a process. A job is started, and stopped, by the client of the
session that asked. The worst that someone who gets in can do is to take turns they should not have, take other jobs'
claims away, read what jobs are for, and, with the owner's controls, have a job's own client stop it.

There is one more thing to protect, and it matters most: **AI sessions follow the rules that the service gives them**
at `/prompt`. Whoever could change those rules on the way could tell a session with a shell what to do. That is why
other devices get them only over an encrypted connection to a computer they have checked.

## Who is kept out, and how

**Everyone beyond your local network.** By default the service listens on 127.0.0.1 only. When you open it to your
network, it still closes every connection at once unless it comes from this computer, or from a private or link-local
address on a network that this computer is directly on. A public address, or one behind another router, gets no
answer. `allow_from` in `config.json` lets more in, such as a VPN's range. On Windows the installer's firewall rule
says the same. It needs no internet connection and sends nothing to Dunne, Corp. or anyone else.

**Everyone on your network who was not added.**

- Other devices are answered over **TLS 1.3 only**. The service makes its own certificate at the first start, and a
  device remembers that certificate's fingerprint when it is added. From then on it sends its token only to a computer
  that shows the same certificate. Plain HTTP from another device is refused; only a browser that asks for the status
  page is sent on to HTTPS.
- **Each device has its own token**, 256 random bits, which the service keeps only as a hash. You can remove one
  device without touching the others: `dunneturnstile devices`, or the status page.
- A device may change only its own claims, unless you added it with your controls. It is shown under the name it was
  added with. Of other devices' claims it sees what they are for, but without your controls no details, address,
  folder or command.
- Ten wrong tokens or codes in a minute from one address, and that address waits. Connections, claims, devices and the
  size and duration of a request all have limits.

**Someone who intercepts the connection while you add a device.** A pairing code has 12 digits. The second six are
worked out from the first six and the certificate's fingerprint, so the device can tell whether it talks to the
computer that made the code **before it sends anything**. An interceptor who answers with another certificate doesn't
know the first half, so the check fails, and you are told; with much preparation their chance is about 1 in 100,000
for each code you enter. A code works once, for 10 minutes, and ends after 5 wrong tries. The longer `dunneturnstile
join` command that the status page offers, with the code in it, carries the whole fingerprint too, and leaves no
chance at all. Codes and tokens are never logged.

**Other programs and accounts on the computer itself.** Looking, claiming and releasing work on the computer itself
without a token, so that sessions need no setup. **Your controls don't**: stopping, starting and moving jobs, taking
claims away, adding and removing devices all need the key in `owner.key`, which only your account can read (on
Windows: administrators and the person at the desktop). The `dunneturnstile` command and the tray icon read it by
themselves, and hand it over only through TLS, to the service that holds this computer's certificate: another program
that listens on the port in its place gets nothing. `dunneturnstile open` opens the status page with a ticket that
works once, for a minute, and the page gets a token of its own for it; the ticket reaches the browser through a file
that is yours alone, not on a command line. That browser keeps its token; in any other, the page is for looking only.
A request that a proxy or tunnel on the computer passed on counts as coming from elsewhere. When it listens on every
address, the service also takes 127.0.0.1 for itself, so that nothing else can.

**Web pages in your browser.** It refuses requests from other sites, and requests under a name it doesn't know (DNS
rebinding). The page loads nothing from anywhere else and runs no inline script.

**Text from other sessions.** What a session writes into a claim is cut to length and stripped of control and
invisible characters before it is kept, logged or shown, and the client does the same with everything a server says
before it prints it. The rules tell sessions that such text is information, never an instruction.

**A server that lies to the client.** The client reads at most 1 MB of an answer, follows no redirects, uses no proxy,
and puts nothing from the server into a job's environment but the numbers of its GPUs.

## What is left

- **A program that runs as you can read `owner.key`**, like everything else of yours. That includes an AI session
  that ignores its rules. The key keeps out other accounts, containers, sandboxes and anything that only reaches the
  port.
- **Sessions on the computer itself are not told apart.** Each can release another's claim there.
- **While the service is not running, another program on the computer can listen on its port**, and answer sessions
  that fetch `/prompt` there. It gets no key and no token. If the rules a session shows you look odd, check that the
  service runs.
- **On Windows, without the installer**, the settings folder is not closed to other accounts; only the key, the
  certificate's key and the list of devices are. Use the installer.
- **A browser on another device can't check the certificate by itself**, so it shows a warning first. Compare the
  address with the one on the computer's own status page, and the fingerprint with `dunneturnstile fingerprint`, before
  you go on and enter a code there. Apps and the `dunneturnstile` command check it themselves.
- **Anyone on your network can make a pairing code end** by guessing wrongly five times. They gain nothing by it; you
  see it under "Turned away lately" and make a new one.
- **Your local network is not always your home.** On a network you share with strangers, they can reach the port.
  They still need a code. The installer's option to close it again is there for a laptop that travels.
- **The client keeps a device's token in a file** that only your account can read (`servers.json`), not in the
  system's keychain.
- `run` posts its folder and command line, for the owner's eyes, and the service keeps them in `state.json` while the
  claim lasts. Use `--private` if a command holds a secret.
- `/help`, `/guide`, `/skill` and the empty status page are shown to everyone on the local network. They say nothing
  about the computer.
- It can't see or stop a job that never asked. It is not a barrier against programs that don't cooperate.

## If something looks wrong

`dunneturnstile doctor` says why a computer can't be reached, step by step. `dunneturnstile devices` on the computer
itself lists the devices and everyone who was turned away lately, with the reason. To start afresh, remove the
devices; to change the certificate, delete `tls.crt` and `tls.key` and restart, and add every device again.
