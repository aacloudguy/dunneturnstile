# Contributing

Bug reports and pull requests are welcome. For a larger change, please open an issue first.

    go vet ./...
    go test ./...            # -short leaves out the tests that build and run the program

The tests start real services on free ports. They don't touch an installed one. To try something by hand, give a
service its own folder and port: `DUNNETURNSTILE_DATA=/some/folder dunneturnstile serve`.

- `sched.go` decides whose turn it is. It knows nothing of networks, clocks or systems, so it is easy to test.
- `server.go` is the service, `main.go` the client, `config.go` the settings, `owner.go` the check for games.
- `tls.go` is the door: the certificate, who may connect at all, TLS or plain. `devices.go` is who may do what: tokens,
  the owner's key, who was turned away. `pair.go` makes and checks codes. `known.go` is the client's side of all three.
  Read [SECURITY.md](SECURITY.md) before you change any of them, and change it with them.
- `sys_*.go` holds what differs per system. `tray_windows.go` is the tray icon.
- `PROMPT.md` is the template for the rules that sessions read. Treat it as code: a change there changes what
  they do. The same goes for `docs/IN_YOUR_PROGRAM.md`, which the service shows at `/guide`, and
  `skills/add-dunneturnstile/SKILL.md`, at `/skill`.
- `packaging/` makes the downloads and tries them, `tools/release/` checks and signs them: see `RELEASE.md`.
- `web/` is the status page. Colours belong in `web/tokens.css`; see `docs/DESIGN_HOUSE_STYLE.md`.

Two rules hold everywhere: the service never stops a process itself, and nobody's work is stopped or
moved without its session being told.
