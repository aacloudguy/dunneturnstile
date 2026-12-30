---
name: add-dunneturnstile
description: Adds DunneTurnstile to an application, new or existing, so that it takes turns with other programs on a shared computer's GPU, RAM and cores, with an easy and safe setup by a 12-digit code over HTTPS. Use when someone wants an app to share an Ollama, a local model or a GPU with other apps or devices (iPhone, iPad, laptop), to add or upgrade DunneTurnstile support, to add its pairing codes, to upgrade an app from before DunneTurnstile 0.2 (plain HTTP, a shared token, 6-digit codes), or to fix an app that ignores its turn. Not for wrapping one command (use `dunneturnstile run`).
---

# Add DunneTurnstile to an application

The app asks the computer that does its heavy work for a turn, waits, works, and makes room. The user switches it on in
the app's settings, and types a 12-digit code once if the work is done by another computer. Where there is no DunneTurnstile, the app works
exactly as it did before.

**Read the protocol first.** This file is how to fit it into an app; the requests, answers and rules are in the guide:
`docs/IN_YOUR_PROGRAM.md` in the DunneTurnstile repository, or `/guide` on any computer that runs it, such as
`curl http://127.0.0.1:7790/guide`. If the two ever disagree, the guide is right.

## 1. Find out what you have

Look before you plan. In the app's code, find:

- **Every call that does heavy work**: local model calls (Ollama, llama.cpp, LM Studio, vLLM), CUDA or Metal jobs, long
  encodes. Search for all of them. One forgotten path, such as image recognition or a background job, defeats the rest.
  Calls to a paid cloud service need no turn.
- **Which computer does that work.** That is the one to ask, not the one the app runs on.
- **Time limits, retries, estimates and concurrency limits** around those calls. They will need changes.
- **Where the app keeps settings and secrets**, how it shows progress and errors, and its languages and tests.
- **Whether it takes turns already.** Search for `7790`, `X-DunneTurnstile-Token`, `DUNNETURNSTILE` and `/claim`. If it
  does, see how: `http://` to another computer, a pasted token or a 6-digit code mean it is from before version 0.2.

Then choose:

| The app | Do |
|---|---|
| Is a script or a single command, and its user is fine with wrapping it | No code: `dunneturnstile run --key K --work "why" --minutes N --gpu -- command`. Stop here. |
| Is a command-line tool that should take turns itself | Sections 2 to 4 and 6, and "A command-line tool" in section 5. |
| Has no turns yet | All of the steps below. |
| Is new | The same. Put all heavy calls behind one function from the start, and take the turn there. |
| Takes turns already | Section 7 only. |

Tell the user what you found and what you will change, before you change it. Ask only what the code can't tell you.

## 2. Decide these with the user's defaults in mind

Unless they say otherwise:

- **It is an option, off by default**, and offered when the app finds the service. An app that is only ever used on a
  shared computer may have it on. "Finds" means that the user opened the settings or tested the address. While it is off, the
  work itself never asks.
- **It is for the home network.** DunneTurnstile answers nobody else. Accept loopback, `10/8`, `172.16/12`, `192.168/16`,
  `169.254/16`, `100.64/10` (Tailscale and the like), `fc00::/7`, `fe80::/10`, names without a dot and names that end in
  `.local`. For any other address, don't ask and never send a token; say why in the settings.
  Parse the address first: `134744072` has no dot but is a public address.
- **Another computer means HTTPS with a certificate check of your own**, never plain HTTP: "Which connection" in the
  guide. Only the computer the app runs on is asked over `http://127.0.0.1`.
- **The address needs no typing**: port 7790 on the host of the model server's address. Keep another port under *Advanced*.

## 3. The client: one module, one lane

Write one small module with one entry point, such as `turns.run(call, on_progress)`, and send every heavy call through it.
Use the app's own HTTP client and language; there is no library to install. One lane per computer holds at most one claim.
Give the module one place that opens connections, and put the certificate check there, so that no request can go around it.

1. **Off, or not a home address:** make the call at once. No request to port 7790.
2. **Look:** `GET /status`, 1 to 2 seconds. Keep three results apart: *present*, *absent*, *needs a code* (a 401
   whose `error` names `DUNNETURNSTILE_TOKEN`, a 429, or a certificate other than the one you kept; another program's 401
   is *absent*). Believe *absent*
   for about 5 minutes. A service that was there and goes silent gets a minute of retries first.
3. **Claim once for everything in progress.** Parallel calls share the claim. Make the key unique to the running copy: the
   app's name and some random letters.
4. **Hold it for a turn of about 5 minutes.** After that, let no new call start before you have looked for a `waiting`
   claim: none, extend; one, let the running calls end, release, and claim again.
5. **When idle, don't release at once.** Loading a model again can take a minute, and people pause between requests. Every
   10 seconds see whether anyone waits, and release then; release after 2 idle minutes in any case.
6. **Before every release, free the memory.** For Ollama: `POST /api/generate` with `{"model": M, "keep_alive": 0}`, and wait
   for the answer; that is enough. The next job may start the moment you release.
7. **Release when the app closes or goes to the background**, if nothing is running. A phone may suspend the app first;
   then the claim ends by itself after 3 minutes, and the app must cope with a claim that is gone.

What to claim, from `/status` and the model's size (Ollama: `size` in `/api/tags`):

| The computer | Claim |
|---|---|
| Has a GPU with its own memory (`memory_gb` above 0) | `gpu=1`, `cpu=1`, `ram=1` |
| Has a GPU that shares its memory (`memory_gb` is 0, such as a Mac) | `gpu=1`, `cpu=1`, `ram=` the model's GB × 1.2 + 1 |
| Has no GPU | `cpu=` half of `cores`, `ram=` as above |
| Needs more RAM than `ram_budget_gb` | `all=1` alone |

The model's GB is its size in bytes / 10⁹; round the result up. If the size isn't known, take 4 GB.

`work` and `details` are read by the owner of the computer. Say what kind of work it is and what a stop would lose. Never a
title, file name, prompt or address of the user's.

## 4. Four things that apps get wrong

- **A 401 is not "absent".** It proves that the computer is shared. Start nothing, say so, and go on by itself once the
  code is entered. Only the user may decide to go ahead without a turn, by switching the option off.
- **Waiting is not slowness.** Start the call's time limit when its turn begins. Leave waiting time out of estimates,
  statistics and "slower than usual" warnings.
- **A stop by the owner is a decision, not an error.** End the call, release, and pause. Don't retry, don't claim again and
  don't switch to a paid service by yourself. Go on when the user says so, and then make the interrupted call again.
- **The check is skipped "to make it work".** A library's switch that accepts any certificate, with no check of your own
  in its place, gives the token to whoever answers. So does checking after the request was sent. Test it: section 6.
- **Waiting must be possible to leave.** Switching the option off, choosing another engine, cancelling and quitting must work
  within seconds while the app is in line, and must take it out of the line.

## 5. The setup, as easy as it can be

In the settings, beside the model server's address:

1. **A switch**, such as *Take turns with other programs*, and one sentence: for a computer that several devices or programs
   share; without DunneTurnstile everything works as usual.
2. **A status line**, filled whenever the user opens the settings or tests the address: found, so they can switch it on;
   connected; not found, so working as usual; asks for a code.
3. **A code field, only when the computer asks for one.** Say where the code is: *on that computer, open DunneTurnstile's
   page and click "Add a device"*. It has 12 digits: allow spaces, use a number keyboard, show it in groups of four, and
   accept Enter. Send along a name that the owner will recognise the device by.
4. **Advanced:** another address.

Check the code against the certificate, then send it with `POST /pair`, exactly as "Ask for a code" in the guide says, and keep
the token it returns together with the fingerprint and the address it is for:

- Keep them in the system's keychain (a server: its secret store or environment). Never in a settings file, a
  database, a log or an answer to the user interface. Send the token to that address only, after the certificate check, and
  don't follow redirects with it.
- Save all three before waiting calls ask again, or they get another 401.
- Give each refusal its own words: the code doesn't fit this computer (your own check; nothing was sent), wrong code (403),
  no code or ended (410), too many tries (429), too many devices (409), an older DunneTurnstile that must be updated
  (no TLS, but plain HTTP answers), no answer.
- A token is for one device. Never copy it to another device or user, and never show it.

While work stands still, say it where the user looks, not only in the settings:

| State | Show | Offer |
|---|---|---|
| In line | *Waiting for a turn on 192.168.1.20, number 2 in line* | |
| Asks for a code | which computer, and that everything waits | **Enter code**, **Stop taking turns** |
| Stopped by the owner | that it made room for something else | **Continue**, **Stop taking turns** |
| 400: can never be granted | the service's `error` | **Stop taking turns** |

Clear the message by itself when the state ends. Screen readers should hear it once, not at every poll. Translate every new
text into all of the app's languages.

**A command-line tool** needs less. Give it a command to switch turns on and off, one to enter the code and one to show the
state. While in line, print the position to stderr when it changes. On a 401, a stop by the owner or a 400, print what
happened and what to do, release, and exit with an error; running it again is the user's *Continue*. Release at the end and on
Ctrl+C: the idle rules matter only for programs that stay open.

Per platform:

- **iPhone, iPad:** `NSLocalNetworkUsageDescription` should mention taking turns. Check the certificate in
  `urlSession(_:didReceive:completionHandler:)`: compare the SHA-256 of `SecCertificateCopyData` of the leaf, and cancel the
  challenge if it differs. No App Transport Security exception is needed for that, and none should be added. Release when
  the app goes to the background.
- **A web page can't ask DunneTurnstile**, which refuses other sites on purpose. Let the app's server or native part do it.
- **An app with a server:** one lane per computer in the server, not one per user or browser tab. With several worker
  processes, each needs its own key, and they wait for each other; better let one process hold the lane.
- **Started by `dunneturnstile run`:** `DUNNETURNSTILE_CLAIMS` holds `address#id` of claims it already has. Don't claim there.

## 6. Test it

Never against a running DunneTurnstile or the real model: other people's work is in that line. Write a small stand-in for the
service and the model server, and shorten the times. At least these, each checked by **what was sent**, not only the result:

- Off, or a public address: nothing is sent to port 7790.
- No service: works as before, and doesn't ask again at once.
- Several calls at once: one claim. The model is unloaded before the release.
- In line: nothing starts early, the position shows, and the wait counts in no time limit.
- **401: nothing ran and no claim was made.** With the right code it goes on by itself.
- A wrong code, an ended code. The token is sent to its own address only, and is in no log, settings file or answer.
- **A stand-in with another certificate**, as someone in between would be: with a code made for the first one, nothing
  is sent, neither the code nor a name. With a token kept for the first one, no request reaches it at all.
- Another computer is never asked over plain HTTP, also not after an error. The guide's example code checks out.
- The owner's stop: the call ends, no new claim is made, and *Continue* makes the call again.
- 400 shows the reason. Switching off while in line works. A service that vanishes, and a claim that expired in sleep.

Then once together with the real program, if its source is at hand: `DUNNETURNSTILE_DATA=<a temporary folder> dunneturnstile serve`, whose
`config.json` has another port in `listen`; with `"listen": "0.0.0.0:<port>"` it makes codes, and `https://127.0.0.1:<port>`
shows its certificate and takes them. Being the same computer, it never asks for a token: the 401 needs your stand-in. Never stop or change an installed one. Run the app's own tests, and look at the
settings and messages on a screen, a narrow one too.

Last, update the app's user guide (how to switch it on, what each message means) and its developer notes.

## 7. An app that already takes turns

Keep its lane. Then find out which DunneTurnstile it was written for.

**Before 0.2** (it asks another computer over `http://`, or sends a pasted token, or takes a 6-digit code). Such an app gets a
401 from a current DunneTurnstile and must stand still, which is right, but it can never connect. Change:

1. **The connection:** `https://` for every computer but the app's own, with the certificate check, in one place.
2. **The code:** 12 digits, checked against the certificate before it is sent, and a `name` with it. Keep the fingerprint
   with the token.
3. **Remove** the field for pasting a token, the 404 fallback "too old for codes", any App Transport Security exception
   for plain HTTP, and every text that tells people to copy a token from `config.json`.
4. **A token saved from before is no longer known.** Delete it, and show the *asks for a code* state. Say once why:
   after the update, each device is added again.
5. The `host` field of a claim is no longer used: the name is given once, with the code.

**Any version.** Compare it with section 4 and the tests in section 6. The usual gaps are a 401 treated as *absent*, waiting
that counts towards a time-out, a new claim after the owner's stop, a release before the model has left the memory, and a
certificate check that can be gone around.

## An example

DunneLearn does all of this in TypeScript: `core/engines/turnstile.ts` is the client, `core/test/turnstile.test.ts` its tests
with a stand-in, in https://github.com/aacloudguy/dunnelearn. It may not be public yet; you don't need it. Follow the
app's own style rather than copying it.
