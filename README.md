# hq

A command center for Claude sessions. Sessions you run yourself send their permission prompts, questions and idle waits to `hq`; you answer from a phone; the answer goes back into the live session and is kept as a log entry.

Still to come: an orchestrator that runs its own workers from a task list, a second brain with an intake agent, and a mail and calendar sweep.

## Run

```sh
go build -o hq ./cmd/hq
./hq ~/hq-store            # or: ./hq -port 8700 ~/hq-store
```

`hq` listens on `127.0.0.1` only and prints two lines:

```
listening on http://127.0.0.1:8700
pair a device at /pair?code=…
```

Once a device is paired the second line is `devices paired: 1` instead, and no code is printed again. A count you do not recognise means something added a device to `~/.hq/device`.

It keeps four files in `~/.hq/`: `url`, the address sessions post to; `token`, which they send; `device`, one line per paired device with its cookie hash and push subscription; and `vapid`, the secret its push key is derived from. The path is fixed on purpose, so `hq` and the sessions agree whatever `XDG_CONFIG_HOME` says.

## Install on a home machine

For a Linux machine that stays on. It needs Go 1.21 or newer (the build fetches the version `go.mod` names), `curl`, Tailscale, and Claude Code signed in.

1. Build it.

   ```sh
   git clone <this repo> ~/hq && cd ~/hq && go build -o hq ./cmd/hq
   ```

2. Run it as a user service, so it outlives the terminal. Save this as `~/.config/systemd/user/hq.service`:

   ```ini
   [Unit]
   Description=hq command center

   [Service]
   ExecStart=%h/hq/hq %h/hq-store
   Restart=on-failure

   [Install]
   WantedBy=default.target
   ```

   ```sh
   systemctl --user daemon-reload
   systemctl --user enable --now hq
   loginctl enable-linger "$USER"    # keeps it running after logout and across reboots
   ```

3. Give it an HTTPS address on your tailnet. HTTPS certificates must be turned on for the tailnet; `tailscale serve` says so if they are not.

   ```sh
   tailscale serve --bg 8700
   tailscale serve status            # shows https://<machine>.<tailnet>.ts.net
   ```

4. Read the pairing code, then follow "Pair a device" with Tailscale running on the phone.

   ```sh
   journalctl --user -u hq -n 5
   ```

5. Follow "Notifications" and "Link sessions".

6. Check it: start `claude`, ask for something that needs permission, and leave the prompt alone. A notification arrives after 6 seconds, and Allow on the phone lets the tool run.

To update: `cd ~/hq && git pull && go build -o hq ./cmd/hq && systemctl --user restart hq`. Paired devices stay paired; open cards are dropped (see Limits).

## Pair a device

Put an HTTPS address in front of the port, then open the printed `/pair?code=…` path on it once. The code works once and the device keeps a cookie.

- Home machine: `tailscale serve --bg 8700`, then `https://<machine>.<tailnet>.ts.net/pair?code=…`.
- Google Cloud Workstation: `https://8700-<workstation host>/pair?code=…`.

On an iPhone, add the page to the home screen first and pair inside the installed app: it keeps its own cookies, apart from Safari's, and notifications only work there. An unpaired device is shown a form that takes the code.

Pairing closes when the first device pairs. To add another (a desktop browser, a Chromebox), tap "Pair another device" at the bottom of the Queue page on a paired device, then open `hq`'s address on the new device and enter the code that page now shows. The code works once and is never printed, so a session that can read `hq`'s terminal cannot pair itself. It stays on the Queue page until it is used or `hq` restarts. Each device answers the same queue and turns on its own notifications.

Devices are not named, so one cannot be removed alone. To unpair them all, stop `hq`, delete `~/.hq/device` and start it again.

## Notifications

Tap "Turn on notifications" on the Queue page. `hq` then sends a push when Claude Code reports that a prompt or an idle session has sat unanswered: 6 seconds for a permission prompt or a question, 60 seconds for an idle session, and not at all if you are typing in that session. Those delays are Claude Code's, not `hq`'s.

A push names the session's directory and the kind of card, for example "shop · permission". What was asked is not in it, so nothing from a session reaches the lock screen or the push service. Tapping it opens the queue at that card.

## Link sessions

For one session:

```sh
claude --plugin-dir /path/to/hq/plugin
```

For every session on the machine:

```sh
claude plugin marketplace add /path/to/hq
claude plugin install hq@hq
```

A session on another machine needs its own `~/.hq/url` holding the HTTPS address and a copy of `~/.hq/token`, both mode 600.

## How it works

The plugin is one script, `plugin/hooks/post.sh`, run by seven hooks. It posts the hook's JSON to `POST /hook`.

| In the session | Hook | What `hq` does |
|---|---|---|
| A permission prompt or a multiple-choice question opens | `PermissionRequest` | Shows a card and holds the request. Your tap answers it; the terminal prompt stays usable the whole time. |
| A tool finishes | `PostToolUse`, `PostToolUseFailure` | Removes the card for that tool call, because you answered at the terminal. |
| A turn ends | `Stop` (`asyncRewake`) | Removes the session's other cards and shows an `idle` card with its last message. A reply wakes the session with your text. |
| You type, or the session ends | `UserPromptSubmit`, `SessionEnd` | Removes that session's cards. |
| A prompt or an idle wait has sat unanswered | `Notification` | Sends one push for that session's oldest card. |

A card exists only while its hook request is held. An ask becomes a file in `<store>/asks/` when you answer it from the phone: YAML frontmatter (`id`, `kind`, `session`, `dir`, `created`, `answered`, `by`, `answer`) followed by what was asked. The Log page lists those files, newest answer first.

Queue order: `permission`, then `question`, then `idle`; oldest first within each.

The device cookie opens the pages and answers cards. The token can only raise cards. A session can read the token, so it must not be able to approve its own prompt.

The reply to a `PermissionRequest` decides whether a tool runs, so the script takes the address and the token from `~/.hq/`, not from variables of its own, and it ignores proxy variables and `~/.curlrc`. That keeps a stray `HQ_URL` or `http_proxy` from sending approvals somewhere else. It is not a defence against a hostile environment: whatever can set `HOME`, `PATH` or `BASH_ENV` for a hook already runs its own code, which is what Claude Code's trust prompt for a project guards.

A page that answers, subscribes or opens pairing must be `hq`'s own. The cookie alone is not enough: another page on a sibling port or host of the same site sends it too, so `hq` refuses any post the browser does not mark same-origin, and no page may frame it.

A permission card shows the whole tool input: a shell command first, then every other field.

Headless runs (`claude -p`) are left alone: the script exits at once when `CLAUDE_CODE_SESSION_ATTENDED` is `0`.

## Limits

- A prompt answered at the terminal leaves no log entry.
- After you deny a prompt at the terminal, its card stays until the session's next event.
- Two identical tool calls waiting at once cannot be told apart; settling one removes the older card.
- Cards do not survive an `hq` restart. An idle session reappears at its next stop.
- A turn that ends on an API error fires `StopFailure`, not `Stop`, so that session gets no idle card.
- The pages do not refresh themselves.
- A notification cannot be answered from the lock screen and is not withdrawn when its card is settled.
- A harness that does not raise Claude Code's `Notification` hook sends no push.
- Measured on Claude Code 2.1.323 in terminal sessions, with a stand-in push service. Not yet tried: a real phone (the page script, the worker, Apple's and Google's push services), the desktop app, the VS Code extension, holds longer than a few minutes, holds through `tailscale serve`, and the systemd unit above running as a service (its syntax passes `systemd-analyze verify`).

## Test

```sh
go vet ./... && go test -race ./... && golangci-lint run ./...
```

The tests drive `hq.Run` and its HTTP interface the way the plugin and a phone do.
