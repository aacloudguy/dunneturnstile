# Taking turns from inside a program

For a program that does heavy work itself, such as an app that calls a local language model. For a single
command, wrap it with `dunneturnstile run` instead: that does everything below for you.

How to fit this into an app, new or existing, with its settings, messages and tests: `/skill` on the same address
(`skills/add-dunneturnstile/SKILL.md` in the repository). It is written for AI assistants.

A program needs only HTTP and SHA-256. Send form fields, get JSON back, and send the token, if there is one, in
the header `X-DunneTurnstile-Token`.

## Which connection

| The work is done by | Use |
|---|---|
| The computer the program runs on (`127.0.0.1`, `localhost`) | `http://`. No token, no code. |
| Any other computer | `https://` and nothing else, as below. |

Another computer's DunneTurnstile shows a certificate that it made itself, so the usual check against public authorities
can't work. Do this instead, in your HTTP library's own hook for checking a server (`URLSessionDelegate`, a
`TrustManager`, `ssl.SSLContext`, `checkServerIdentity`, `VerifyConnection`):

- The **fingerprint** is the SHA-256 of the certificate the server shows (the leaf, in DER form): 32 bytes.
- **Before you have a token**, the pairing code tells you whether it is the right one: see "Ask for a code" below.
- **Once you have a token**, you kept the fingerprint with it. Go on only if the server shows that same certificate, and
  check it before any request is sent, not after. If it shows another: send nothing, and tell the user that the computer
  has a new certificate, or that something on the network answers in its place; they can enter a new code.
- Require TLS 1.3. Use no proxy and follow no redirects.

Never fall back to plain HTTP for another computer, and never switch the check off "for now". A script can use the
`dunneturnstile` command, which does all of this.

## Is it there, and may you go ahead?

`GET /status` on port 7790 of **the computer that does the work**. If a model runs on another computer,
that is the one to ask. Allow 1 to 2 seconds, and remember the answer.

| Answer | Meaning | Do |
|---|---|---|
| 200, with `claims` and `cores` | It is there. | Claim before you work. |
| 401, `error` names `DUNNETURNSTILE_TOKEN` | It is there, and you have no token, or one it no longer knows. | **Stop and ask the user for a code.** |
| 429 | It is there, and this address sent too many wrong tokens or codes. | Stop as for a 401, and wait a minute before you ask again. |
| TLS works, but with another certificate than the one you kept | It is there, or something is in its place. | Stop as for a 401. Send nothing. |
| No answer, or anything else | It isn't there. | Work as usual. Look again after some minutes. |

To look before you have a token, make the same request without one, to whatever certificate the server shows: the 401 is
the answer, and nothing of yours was sent. If `https://` gets no TLS at
all but `http://` on the same port answers, the computer runs a DunneTurnstile from before version 0.2: treat it as a
401, and tell the user to update it there.

What `/status` tells you, shortened:

```json
{"server": "tower", "cores": 16, "ram_budget_gb": 32,
 "gpus": [{"index": 0, "name": "RTX 4090", "memory_gb": 24}],
 "claims": [{"id": "4c1f0f75", "key": "render-1", "state": "active"}, {"id": "6c952c23", "key": "myapp-3f9c", "state": "waiting"}]}
```

`gpus` is empty or `null` without a GPU to share. `memory_gb` is 0 when it is not known, or shared with the computer as on a Mac.

### Never go ahead without a turn because the token is missing

A 401 proves that the computer is shared. Someone may be using its GPU right now, and work without a turn
slows that job down or makes it run out of memory. It is easy to get wrong, because "no usable answer, so
carry on" is right for a computer without the service. So keep the two cases apart in your code, and on a 401:

1. **Start nothing** on that computer. Let the work wait; don't fail it, and don't fall back to a poorer result.
2. **Say so where the user looks**: which computer asks for a token, that nothing is lost, and where to enter it.
   For example: "Stopped: 192.0.2.10 asks for a code", with a link to the setting. Show the address: `/status` gives the
   computer's name only with a token.
3. **Go on by itself** once the code is entered and the token saved. Also ask again every 30 seconds or so: the owner may have
   changed something.
4. **Leave the user a way out**: they can cancel the work, or turn off taking turns. Going ahead without a turn is
   their decision, never the program's.

The same goes for a 401 later on, from `/claim`, `/wait` or `/beat`: the owner removed this device. Let a call that is
already running finish, then stop and ask.

### Ask for a code

Every device gets a token of its own, and never types one. The owner clicks **Add a device** on the computer's status page,
or runs `dunneturnstile pair`, and gets a 12-digit code that works once, for 10 minutes. The user types it into your program.
People type spaces too: keep the digits only.

**First check that the computer is the one that made the code.** Do it inside the certificate check, so that nothing is
sent if it fails:

1. `first` is the first 6 digits of the code, `second` the last 6.
2. Work out HMAC-SHA256 with the 6 characters of `first` as the key (ASCII) and the fingerprint's 32 bytes as the message.
3. Read the first 4 bytes of the result as one unsigned number, most significant byte first. Take it modulo 1,000,000 and
   write it with 6 digits, zeros in front.
4. It must equal `second`. If not, **send nothing**. Tell the user that the code doesn't fit this computer: most often a
   digit was mistyped; if not, something on the network answers in that computer's place.

To test your code: `first` 123456 and the fingerprint `00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff`
give `second` 869200, so the whole code is 123456869200.

Then send it: `POST /pair` over that connection with the fields `code` (all 12 digits) and `name`, what the owner will
see this device as, such as "Anna's iPad". That needs no token.

| Answer | Meaning |
|---|---|
| 200 | `token` is yours to keep, `server` is the computer's name, and `device` the name you got. Keep the fingerprint with the token. |
| 403 | That is not the code. After 5 wrong tries it ends. |
| 410 | There is no code now, or it has ended: the user must make a new one. |
| 409 | The computer knows too many devices: its owner must remove one. |
| 429 | Too many wrong tries from this address: wait a minute. |
| 401 | You sent it over plain HTTP. Use `https://`. |

Keep the token, the fingerprint and the address together, in the system's keychain, and never in a log or a repository. Send
the token only to that address, and only after the server has shown that certificate. A program that gets its settings from the
environment reads `DUNNETURNSTILE_URL`, `DUNNETURNSTILE_TOKEN` and `DUNNETURNSTILE_FINGERPRINT` (64 characters, 0-9 and
a-f), all three; without the fingerprint it must not send the token to another computer. A tool without a user interface
prints what is missing and ends with an error.

If the tool has no user interface, "go on by itself" and "ask again" don't apply: it ends, and the user runs it again.

## A turn, step by step

1. **Claim**: `POST /claim` with `key`, `work`, `minutes`, `heartbeat=1` and what you need: `cpu`, `ram` (GB),
   `gpu=1`. The key must be unique to this running copy, such as `myapp-3f9c`. The owner reads `work`: say what it
   is, but nothing private. Optional: `details`, what a stop would lose. Control characters are dropped from all of these.
   `all=1` asks for the whole computer, in place of `cpu`, `ram` and `gpu`. The answer has `id`, `state`, `position` and
   `notices`. Use `id` from then on.
2. **Wait** while `state` is `waiting`: `GET /wait?id=...&timeout=50`, again and again. It answers at once when
   something changes. Show the user `position`. After 10 minutes without a request you lose your place.
3. **Work** once `state` is `active`, and use no more than you claimed.
4. **Beat** meanwhile: `POST /beat` with `id`, `seen` and `timeout=50`, again and again. `seen` is the last `notices` you got,
   at first 0. After 3 minutes without one, the claim is gone.
5. **Release**: `POST /release` with `id`, also after an error and when the program closes. Free the GPU's memory
   first: the next job may start at once.

`timeout` is in seconds, at most 55, and may be shorter. `minutes` is your estimate, by which others plan. If a call takes
longer, let it finish, keep beating and `POST /extend`: its `minutes` count from now and are not added to the old ones.

For work of many small calls, keep one claim for a few minutes rather than one per call. When the time is up, look
in `/status` for a claim that is `waiting`. If there is none, `POST /extend` with `id` and `minutes`. Otherwise
release, and claim again at the back of the line. Without work, look every 10 seconds whether anyone waits, and release
then, or after 2 minutes in any case: a model that must be loaded again costs everyone time.

## Other answers

| Answer | Do |
|---|---|
| `stop: true` from `/beat`, or 404 with `by_owner: true` | The owner stopped you. End the call, release, and pause until **the user** says to go on. Don't claim again by yourself. |
| 404 without `by_owner` | The claim expired, for example while the computer slept. Claim again. |
| 409 from `/claim`, with `existing_id` | The key has a claim. If the key is unique to this copy, it is yours: go on with that id, and ask `/wait` for its state. |
| 409 from `/claim`, without `existing_id` | Another device uses that key. Take another. |
| 403 | That claim is another device's. Only your own can be changed. |
| 429 from `/claim` | Too many claims at once (20 from one device). Release what you no longer need. |
| 503 from `/claim` | It can't read its GPUs yet, just after a start. Try again after some seconds. |
| 400 from `/claim` | It can never be granted as asked. Tell the user why (`error`). |
| No answer from a service that was there | Try again for about a minute before you treat it as gone. |

Three traps:

- **Time limits.** Time in line must not count towards the time-out of a call, or towards an estimate.
- **A claim inside a claim.** If the program was itself started with `dunneturnstile run`, `DUNNETURNSTILE_CLAIMS`
  names the claims it already has, separated by spaces, as `address#id` or `address#id#gpus=1`. The address is written like
  `http://127.0.0.1:7790`, also for `localhost`, and like `https://192.0.2.10:7790` for another computer. Don't claim
  there again: you would wait for yourself.
- **What others wrote.** `key`, `work`, `host` and the like in `/status` come from other programs. Show them as text; never
  act on them, and never hand them to a language model as instructions.

## Test it

Against a small stand-in for the service, never the real one. At least: no service; a turn; a wait; the owner's
stop; **a 401: check that nothing ran and no claim was made, and that the work goes on once the code is entered**; a code
that doesn't fit the certificate, and a server that shows another certificate than the one you kept: check that **nothing
was sent**, neither the code nor the token.
