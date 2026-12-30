# Changelog

## 0.2.3

- Help and the documents say when an address is `http://` (on the computer itself) and when `https://` (from every other
  device), and that a browser keeps your controls once you opened the page with them.
- The line for the sessions of another computer, on the status page there, also works in PowerShell.

## 0.2.2

- **Add a device** asks what you want to add: a Mac, a Windows or Linux computer, an app or a browser. It then shows the steps
  for just that, with commands that work without PATH, and says when the device was added.
- `dunneturnstile join` ends with commands that work as they are shown, also in PowerShell and without PATH.
- If this computer has several addresses, the one that leads to the network comes first, not one of a virtual machine.
- The list of devices no longer fails on the status page when nobody was ever turned away.
- No more notice about `token` and `owner_token` in `config.json`. They still do nothing and may stay.

## 0.2.1

- Windows: setup adds the `dunneturnstile` command to PATH, and removing the program takes it out again. Terminals that were
  open already must be opened again. On macOS and Linux the installer says so if `~/.local/bin` is not in PATH.
- The status page has **Help**, also at `/help`: what to do when the command is not found, how to get your controls, how to
  add another computer, an app or a browser, and what to check when one can't connect.
- **Add a device** says what to do in the installer when other devices are not allowed yet.

## 0.2.0

Locked down before the first public version. **Other devices must be added again, and apps that take turns must be
updated**: see "Coming from 0.1" in the README. Nothing changes for sessions on the computer itself.

- Other devices are answered over HTTPS only (TLS 1.3, a certificate of the service's own, checked by its fingerprint), and
  only from the local network; `allow_from` lets in more. Plain HTTP from another device gets a 401.
- Every device has its own token, which you can remove: `dunneturnstile devices`, and on the status page. A device can
  change only its own claims. `token`, `owner_token` and `allow_open_lan` are no longer used.
- Pairing codes have 12 digits. A device can tell from the code whether it talks to the right computer before it sends
  anything. `dunneturnstile join ADDRESS` adds another computer.
- Your controls need a key that only your account can read. The command and the tray icon use it by themselves, over TLS;
  `dunneturnstile open` opens the status page with them. `dunneturnstile pair --controls` adds a device that has them too.
- `dunneturnstile doctor` says why a computer can't be reached. The status page and `dunneturnstile devices` show who was
  turned away, and why. `dunneturnstile prompt` and `fingerprint` are new too.
- Limits on connections, claims, devices and wrong tries. Control characters are dropped from everything sessions write
  and from everything a server answers. The client follows no redirects and reads no endless answers.
- For apps: `docs/IN_YOUR_PROGRAM.md` has the new connection and code, and the skill upgrades an app from 0.1.

## 0.1.4

First version, never published: a service, a client and a status page for macOS, Windows and Linux. One installer option opens it to
your home network, and a 6-digit code adds a device. A skill for Claude adds all this to other apps.
