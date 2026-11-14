# hq

A command center for Claude sessions. Sessions you run yourself send their permission prompts, questions and idle waits to `hq`; you answer from a phone; the answer goes back into the live session and is kept as a log entry.

It also keeps a task list. Each task goes to a Claude worker in its own git worktree, and the worker's questions and finished work arrive on the same queue. A chat box on the Tasks page talks to an orchestrator that can add tasks for you.

Still to come: merging a worker's branch from the phone, merging low-risk work without asking, a second brain with an intake agent, and a mail and calendar sweep.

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

The store holds `asks/` (answered cards), `tasks/`, `chat/` (messages to the orchestrator and its replies) and `work/` (one git worktree per task).

`hq` refuses to start while `ANTHROPIC_API_KEY` is set: workers would bill that API account instead of the Claude account `claude` is signed in to.

## Install on a home machine

For a Linux machine that stays on. It needs Go 1.21 or newer (the build fetches the version `go.mod` names), `curl`, `git`, Tailscale, and Claude Code signed in.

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
   # Workers need claude, git and go. A user service does not read your shell's PATH, so name their directories.
   Environment=PATH=%h/.local/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin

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

5. Follow "Notifications", "Link sessions" and "Tasks".

6. Check it: start `claude`, ask for something that needs permission, and leave the prompt alone. A notification arrives after 6 seconds, and Allow on the phone lets the tool run.

To update: `cd ~/hq && git pull && go build -o hq ./cmd/hq && systemctl --user restart hq`. Paired devices stay paired and open tasks carry on; session cards are dropped (see Limits).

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

## Tasks

On the Tasks page, add a task: what you want, in your words, and the full path of the git repository it is for. `hq` then:

1. creates a worktree at `<store>/work/<task id>` on a new branch `hq/<task id>`;
2. runs a Claude worker there, which edits files, may run `go test`, `go vet` and `gofmt`, and commits on that branch;
3. puts the worker's result on the Queue and sends a push at once.

| Card | When | Your answers |
|---|---|---|
| `decision` | The worker needs a call only you can make. | One of its options, or your own text. The worker carries on with it. |
| `review` | The worker says it is finished. | Accept closes the task. Any other text goes back to the worker as feedback. |
| `failure` | The run did not produce a usable result. The card shows the error. | Retry runs the failed turn again, with the answer it carried. Your own text is sent instead. |

Cancel on the Tasks page stops the worker and closes the task. At most two workers run at once; the rest wait their turn.

A worker never pushes or merges. To take its work, merge the branch yourself:

```sh
git -C /path/to/repository merge hq/<task id>
```

The chat box at the top of the Tasks page sends a message to the orchestrator: a Claude turn with no tools that sees the task list and the last ten exchanges. It answers, and it can add tasks, which start at once. It can only add a task in a repository an earlier task has already used, so the first task for a repository goes through the form. It cannot cancel or change a task.

## How it works

The plugin is one script, `plugin/hooks/post.sh`, run by seven hooks. It posts the hook's JSON to `POST /hook`.

| In the session | Hook | What `hq` does |
|---|---|---|
| A permission prompt or a multiple-choice question opens | `PermissionRequest` | Shows a card and holds the request. Your tap answers it; the terminal prompt stays usable the whole time. |
| A tool finishes | `PostToolUse`, `PostToolUseFailure` | Removes the card for that tool call, because you answered at the terminal. |
| A turn ends | `Stop` (`asyncRewake`) | Removes the session's other cards and shows an `idle` card with its last message. A reply wakes the session with your text. |
| You type, or the session ends | `UserPromptSubmit`, `SessionEnd` | Removes that session's cards. |
| A prompt or an idle wait has sat unanswered | `Notification` | Sends one push for that session's oldest card. |

A session's card exists only while its hook request is held, and a worker's card while `hq` runs. An ask becomes a file in `<store>/asks/` when you answer it from the phone: YAML frontmatter (`id`, `kind`, `session`, `dir`, `created`, `answered`, `by`, `answer`) followed by what was asked. The Log page lists those files, newest answer first.

Queue order: `permission`, `question`, `decision`, `review`, `failure`, then `idle`; oldest first within each. A session's prompt leads because it blocks that session now.

The device cookie opens the pages and answers cards. The token can only raise cards. A session can read the token, so it must not be able to approve its own prompt.

The reply to a `PermissionRequest` decides whether a tool runs, so the script takes the address and the token from `~/.hq/`, not from variables of its own, and it ignores proxy variables and `~/.curlrc`. That keeps a stray `HQ_URL` or `http_proxy` from sending approvals somewhere else. It is not a defence against a hostile environment: whatever can set `HOME`, `PATH` or `BASH_ENV` for a hook already runs its own code, which is what Claude Code's trust prompt for a project guards.

A page that answers, subscribes or opens pairing must be `hq`'s own. The cookie alone is not enough: another page on a sibling port or host of the same site sends it too, so `hq` refuses any post the browser does not mark same-origin, and no page may frame it.

A permission card shows the whole tool input: a shell command first, then every other field.

A task is a file in `<store>/tasks/`, in the same format as an ask. Its id is also its worker's Claude session id, so a worker is resumed by task id alone. Open means it has no `answered` time; closing writes `answer: Accept` or `answer: cancel`. Each turn of a worker is one `claude -p --restricted` run that returns a typed result; `hq` turns that result into the card. A message to the orchestrator is a file in `<store>/chat/`.

Only a paired device can add or cancel a task or message the orchestrator. A session cannot post events in a worker's name, so it cannot dismiss a worker's card. The orchestrator's prompt holds your messages, its own replies and the task list, and never a worker's report, so a worker cannot ask it for more tasks.

A worker runs as you. `--restricted` keeps its file edits inside the worktree and limits what it may run, which guards against slips, not attacks: `go test` runs code the worker wrote, and read-only shell commands can read any file you can. Its commits carry the machine's git identity.

Headless runs (`claude -p`) are left alone: the script exits at once when `CLAUDE_CODE_SESSION_ATTENDED` is `0`.

## Limits

- A prompt answered at the terminal leaves no log entry.
- After you deny a prompt at the terminal, its card stays until the session's next event.
- Two identical tool calls waiting at once cannot be told apart; settling one removes the older card.
- Cards do not survive an `hq` restart. An idle session reappears at its next stop. Each open task's worker is run once more to give its result again, which costs one model turn and one push per open task.
- Tasks start in the order they were added. There is no priority.
- A task needs a git repository with at least one commit.
- Every worker gets the same commands (`go test`, `go vet`, `gofmt`, `git add`, `git commit`), so only a Go repository can be tested by its worker.
- The first run of a new task begins with a resume that fails after about two seconds; that is how `hq` learns the session does not exist yet.
- A review card shows the worker's report, not the diff.
- A worker's turn has no time limit. One that hangs holds one of the two slots until you cancel its task, and the Tasks page shows a waiting task and a running one both as open.
- If `hq` is killed with SIGKILL outside systemd, its workers keep running. Stop them before the next start, or two workers share one worktree. Ctrl-C, SIGTERM and a closed terminal stop them.
- An answer tapped in the second `hq` takes to stop can be logged without reaching the worker, which then asks again after the restart.
- Worktrees and `hq/<task id>` branches are never removed. Prune them with `git worktree remove` and `git branch -d`.
- A message to the orchestrator holds its request open for the whole turn, a few seconds. A turn cut short by an `hq` restart leaves the message with no reply.
- A file placed in `<store>/tasks/` by anything running as you starts a worker at the next `hq` start, the same way a line added to `~/.hq/device` pairs a device.
- A turn that ends on an API error fires `StopFailure`, not `Stop`, so that session gets no idle card.
- The pages do not refresh themselves.
- A notification cannot be answered from the lock screen and is not withdrawn when its card is settled.
- A harness that does not raise Claude Code's `Notification` hook sends no push.
- Measured on Claude Code 2.1.323 in terminal sessions, with a stand-in push service; tasks and the orchestrator on 2.1.325 against one toy repository. Not yet tried: a real phone (the page script, the worker, Apple's and Google's push services), the desktop app, the VS Code extension, holds longer than a few minutes, holds through `tailscale serve`, and the systemd unit above running as a service (its syntax passes `systemd-analyze verify`).

## Test

```sh
go vet ./... && go test -race ./... && golangci-lint run ./...
```

The tests drive `hq.Run` and its HTTP interface the way the plugin and a phone do.
