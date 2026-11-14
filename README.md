# hq

A command center for Claude sessions. Sessions you run yourself send their permission prompts, questions and idle waits to `hq`; you answer from a phone; the answer goes back into the live session and is kept as a log entry.

It also keeps a task list. Each task goes to a Claude worker in its own git worktree. An orchestrator stands between the workers and you: it orders the tasks, answers a worker's question when your own stated principles settle it, and merges finished work that passes its tests and a judge. Everything else arrives on the same queue, and every answer it gave and every merge it made is in the log. A chat box on the Tasks page talks to it.

Still to come: a boundary that keeps a worker away from your files, a second brain with an intake agent, and a mail and calendar sweep.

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
3. lets the orchestrator settle the worker's result if it can, and puts the rest on the Queue with a push.

### What the orchestrator settles without you

| The worker | The orchestrator | You get a card when |
|---|---|---|
| asks a question | answers it with one of the worker's own options, if a principle of yours or what you wrote for the task settles it | it has any doubt, the quote it gives is not word for word yours, you have stated no principle, or it has already answered three questions in a row for that task |
| says it is finished | merges the work into the repository, if it changes only Go source and README files, `hq`'s own `go test ./...` passes, and a judge finds the diff does what you asked, adds nothing else and is low risk | the repository is not a Go module, another kind of file changed, a test fails, no test ran, the worker left a file uncommitted, or the judge objects or does not answer |

Every answer and every merge it makes is on the Log page marked `orchestrator`, with the question or the report, its answer, your words it quoted, the files changed and the judge's reason. A decision it cannot write to the log, it does not make. A card it leaves to you says why.

The judge is a Claude turn with no tools. It reads what you wrote and the diff, as the bytes that would land, and never the worker's report. All three of its answers must be yes; a verdict with one missing counts as no. The diff is another agent's text, so it is handed over between two marker lines made for that turn.

The judge is a model, and a diff can be written to mislead one. So one rule is in code and no verdict overrides it: a change merges without you only if every file it touches is an ordinary file, is Go source (`.go`) or a `README.md`, and sits outside hidden directories and `vendor/`. `go.mod`, CI and build files, scripts, symlinks, executables, other Markdown such as `CLAUDE.md`, and anything under `.github/` always come to you.

`hq` checks the quote behind an answer in code: it must appear in a principle or in what you wrote for the task, and be at least 12 characters long. For a task the orchestrator added from a message, what you wrote is that message, not the orchestrator's wording of the task, and the judge is shown both. The check proves the words are yours, not that they fit the question.

### Principles

State a standing rule in the chat box, for example "Never add a dependency for a few lines of code." The orchestrator marks the message as a principle and `hq` keeps it word for word in `<store>/chat/`. The Tasks page lists your principles. To retract one, delete its file there (`grep -l 'kind: principle' <store>/chat/*`).

### Cards

| Card | When | Your answers |
|---|---|---|
| `decision` | The worker needs a call the orchestrator could not make for you. | One of its options, or your own text. The worker carries on with it. |
| `review` | The worker says it is finished and the orchestrator did not merge it. The card shows the report, why it was not merged, and the files that would land once `hq` could list them. | Accept merges the work and closes the task. Any other text goes back to the worker as feedback. |
| `failure` | The run did not produce a usable result. The card shows the error. | Retry runs the failed turn again, with the answer it carried. Your own text is sent instead. |

### Merging

A merge, yours or the orchestrator's, has the same steps:

1. `hq` merges the repository's checked-out branch into the task's branch, in the worktree.
2. It lists the files that differ. The orchestrator then runs the tests and the judge on exactly that commit.
3. It fast-forwards the repository to that commit.

What protects your checkout:

- `hq` runs one command there, `git merge --ff-only --no-overwrite-ignore`. Git refuses it when it would overwrite an uncommitted change or an ignored file of yours.
- Nothing lands if the repository is on no branch, as in the middle of a rebase, or if its branch or commit changed while the work was checked.
- Your Accept is for the list of files on the card. If the list has changed since, for example because you switched branches, you get a new card with the new list first.
- It never pushes.

If a step fails, the next card shows git's message, and the task's branch is put back to the worker's own commits.

### Order

At most two workers run at once; the Tasks page marks the rest "waiting for a worker". When a slot frees, it goes to the waiting task that is first in the orchestrator's order, which is also the order of the Tasks page and of workers' cards on the Queue. Each message you send lets the orchestrator reorder the open tasks; say what is urgent. A task added from the form goes last until then.

Cancel on the Tasks page stops the worker and closes the task.

The chat box at the top of the Tasks page sends a message to the orchestrator: a Claude turn with no tools that sees your principles, the task list and the last ten exchanges. It answers, it can add tasks, which start at once, and it can reorder them. It can only add a task in a repository an earlier task has already used, so the first task for a repository goes through the form. It cannot cancel a task or change its text.

## How it works

The plugin is one script, `plugin/hooks/post.sh`, run by seven hooks. It posts the hook's JSON to `POST /hook`.

| In the session | Hook | What `hq` does |
|---|---|---|
| A permission prompt or a multiple-choice question opens | `PermissionRequest` | Shows a card and holds the request. Your tap answers it; the terminal prompt stays usable the whole time. |
| A tool finishes | `PostToolUse`, `PostToolUseFailure` | Removes the card for that tool call, because you answered at the terminal. |
| A turn ends | `Stop` (`asyncRewake`) | Removes the session's other cards and shows an `idle` card with its last message. A reply wakes the session with your text. |
| You type, or the session ends | `UserPromptSubmit`, `SessionEnd` | Removes that session's cards. |
| A prompt or an idle wait has sat unanswered | `Notification` | Sends one push for that session's oldest card. |

A session's card exists only while its hook request is held, and a worker's card while `hq` runs. An ask becomes a file in `<store>/asks/` when you answer it from the phone, or when the orchestrator settles it for you: YAML frontmatter (`id`, `kind`, `session`, `dir`, `created`, `answered`, `by`, `answer`) followed by what was asked. The Log page lists those files, newest answer first.

Queue order: `permission`, `question`, `decision`, `review`, `failure`, then `idle`. Within a kind, workers' cards follow the orchestrator's order of their tasks, and sessions' cards are oldest first. A session's prompt leads because it blocks that session now.

The device cookie opens the pages and answers cards. The token can only raise cards. A session can read the token, so it must not be able to approve its own prompt.

The reply to a `PermissionRequest` decides whether a tool runs, so the script takes the address and the token from `~/.hq/`, not from variables of its own, and it ignores proxy variables and `~/.curlrc`. That keeps a stray `HQ_URL` or `http_proxy` from sending approvals somewhere else. It is not a defence against a hostile environment: whatever can set `HOME`, `PATH` or `BASH_ENV` for a hook already runs its own code, which is what Claude Code's trust prompt for a project guards.

A page that answers, subscribes or opens pairing must be `hq`'s own. The cookie alone is not enough: another page on a sibling port or host of the same site sends it too, so `hq` refuses any post the browser does not mark same-origin, and no page may frame it.

A permission card shows the whole tool input: a shell command first, then every other field.

A task is a file in `<store>/tasks/`, in the same format as an ask. Its id is also its worker's Claude session id, so a worker is resumed by task id alone. Open means it has no `answered` time; closing writes `answer: Accept` or `answer: cancel`, and `by: device` or `by: orchestrator`. Each turn of a worker is one `claude -p --restricted` run that returns a typed result; the orchestrator settles that result or `hq` turns it into a card. A message to the orchestrator is a file in `<store>/chat/`, of kind `chat` or `principle`.

Only a paired device can add or cancel a task or message the orchestrator. A session cannot post events in a worker's name, so it cannot dismiss a worker's card. The chat turn's prompt holds your messages, its own replies and the task list, and never a worker's report, so a worker cannot ask it for more tasks or plant a principle. A worker's question does reach the turn that answers it, which can only pick one of the worker's own options. The judge reads the task and the diff alone, so an answer the orchestrator gave cannot widen what merges.

A worker runs as you. `--restricted` keeps its file edits inside the worktree and limits what it may run, which guards against slips, not attacks: `go test` runs code the worker wrote, and read-only shell commands can read any file you can. Its commits carry the machine's git identity.

Headless runs (`claude -p`) are left alone: the script exits at once when `CLAUDE_CODE_SESSION_ATTENDED` is `0`.

## Limits

- A prompt answered at the terminal leaves no log entry.
- After you deny a prompt at the terminal, its card stays until the session's next event.
- Two identical tool calls waiting at once cannot be told apart; settling one removes the older card.
- Cards do not survive an `hq` restart. An idle session reappears at its next stop. Each open task's worker is run once more to give its result again, and the orchestrator settles that result again: one worker turn per open task, plus a test run and a judge turn, or an answer turn, and a push for what it leaves to you.
- The orchestrator's order is not stored. After a restart the oldest task leads until your next message.
- The orchestrator reorders only when you send it a message.
- Work the judge or the tests reject comes to you as a card; the orchestrator does not send it back to the worker itself.
- A restart judges every finished task again, so work that waited for your tap may be merged by the orchestrator instead.
- A principle is used to answer workers' questions and to order tasks. The judge does not read principles, so "always ask me before touching sign-in" does not stop a merge.
- A worker can read `<store>/chat/`, so it can word a question to fit a principle. It still gets only one of its own options back.
- Work is merged into whatever branch is checked out in the repository at that moment, which may not be the branch the task started from. The card's file list is made against that branch.
- Two tasks in one repository that finish at the same moment: the second is not merged and comes to you as a card.
- A merge commit `hq` makes carries the machine's git identity and signing settings. A git step that takes longer than two minutes, such as one waiting for a passphrase or on a slow hook, is stopped and reported on the card.
- A cancel that arrives while a merge is under way loses: the work lands and the task is recorded as accepted.
- The order is not in the log.
- A task needs a git repository with at least one commit.
- Every worker gets the same commands (`go test`, `go vet`, `gofmt`, `git add`, `git commit`), so only a Go repository can be tested by its worker.
- The first run of a new task begins with a resume that fails after about two seconds; that is how `hq` learns the session does not exist yet.
- A review card shows the worker's report and the files changed, not the diff.
- Only a Go module can be merged without your tap: `go test ./...` is the one test `hq` runs itself.
- A file the worker leaves uncommitted stops the merge. For the orchestrator that includes a file git ignores, such as a build artefact, because its tests would have read it.
- A worker's turn has no time limit. One that hangs holds one of the two slots until you cancel its task.
- If `hq` is killed with SIGKILL outside systemd, its workers keep running. Stop them before the next start, or two workers share one worktree. Ctrl-C, SIGTERM and a closed terminal stop them.
- An answer tapped in the second `hq` takes to stop can be logged without reaching the worker, which then asks again after the restart.
- Worktrees and `hq/<task id>` branches are never removed, merged ones included. Prune them with `git worktree remove` and `git branch -d`. Until then the branch is the record of what a merge brought in.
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
