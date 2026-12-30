# For AI assistants

- **To add DunneTurnstile to an app, or to upgrade one that has it:** follow
  [skills/add-dunneturnstile/SKILL.md](skills/add-dunneturnstile/SKILL.md). It works in any project and any language. The
  protocol is in [docs/IN_YOUR_PROGRAM.md](docs/IN_YOUR_PROGRAM.md).
- **To take turns yourself before a heavy job:** `curl http://127.0.0.1:7790/prompt`, and follow it.
- **To change DunneTurnstile itself:** read [CONTRIBUTING.md](CONTRIBUTING.md). If a change affects apps, change the guide,
  the skill and `CHANGELOG.md` with it. Never test against an installed service, and never print a token.
