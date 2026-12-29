# hq

A command center for Claude workers. `hq` keeps a task list. Each task goes to a Claude worker in its own worktree, a clone of the repository. An orchestrator stands between the workers and you: it orders the tasks, answers a worker's question unless only you can decide it, and merges finished work that passes its tests and a judge. Everything else arrives on one queue that you answer from a phone, and every answer, yours or its own, and every merge it made is in the log. The Chat page talks to it.

Only `hq`'s own workers reach the queue. A Claude session you run yourself is ignored: its prompts stay at its terminal.

Once a day the orchestrator reviews the tasks that closed since its last review, says on the Log page what keeps going wrong, and proposes up to three tasks to fix it. A proposal becomes a task only when you tap Add task, and that task's work is always yours to review.

Still to come: a boundary that keeps a worker away from your files, a second brain with an intake agent, and a mail and calendar sweep.

## Run

```sh
go build -o hq ./cmd/hq
./hq ~/hq-store            # or: ./hq -port 8700 ~/hq-store
```

`hq` listens on `127.0.0.1` only, unless you pass `-listen`, and prints two lines:

```
listening on http://127.0.0.1:8700
pair a device at /pair?code=…
```

Once a device is paired the second line is `devices paired: 1` instead, and no code is printed again. A count you do not recognise means something added a device to `~/.hq/device`.

A device let in through Tailscale is counted once it turns on notifications.

`-repo` names a repository on this machine for the Tasks page to offer before any task has used it: `./hq -repo /home/you/project -repo /home/you/other ~/hq-store`. Give it once for each repository. `hq` does not start if one is not the full path of a git repository. The orchestrator's chat still adds tasks only in repositories an earlier task used.

`-evaluate` sets how often the orchestrator reviews `hq`'s own work, 24 hours unless you say: `./hq -evaluate 12h ~/hq-store`. `-evaluate 0` turns the review off. See "Review of hq's own work" below.

`-listen` sets the address `hq` serves on, for a proxy that runs in another container: `./hq -listen 0.0.0.0 ~/hq-store`. Keep `hq` behind that proxy, never on a public address. `url` names the address `hq` listens on, or `127.0.0.1` when it listens on every address.

`-tailscale` puts `hq` on your tailnet as a machine of its own, with no proxy: `./hq -tailscale hq ~/hq-store`. It serves HTTPS at `https://hq.<tailnet>.ts.net`, and every device signed in to Tailscale as you is let in there without a pairing code. See [Sign in with Tailscale](#sign-in-with-tailscale).

It keeps eight files in `~/.hq/`: `url`, the address its workers post to; `token`, which they send; `worker`, the key its own workers send with a permission prompt, made anew at each start; `device`, one line per paired device with its cookie hash and push subscription; `vapid`, the secret its push key is derived from; `github`, the secret GitHub signs its webhook with (see [Conflicts GitHub tells hq of](#conflicts-github-tells-hq-of)); `orchestrator`, the key the orchestrator's chat turns read `hq` with; and `asker`, the key of an app that may only ask you (see [A question from another agent](#a-question-from-another-agent)). The path is fixed on purpose, so `hq` and its workers agree whatever `XDG_CONFIG_HOME` says.

With `-tailscale`, `~/.hq/tailscale/` holds the state and HTTPS certificate of `hq`'s machine on the tailnet. Delete it to sign that machine out.

The store holds `asks/` (answered cards), `tasks/`, `chat/` (messages to the orchestrator and its replies), `cleared` (when the chat was last cleared), `principles/` (the folder that holds `COMMANDMENTS.md`, the document of your principles), `essay` (the orchestrator's essay on them) and `work/` (one worktree per task not yet marked done, each a clone of the task's repository).

`-temporal` and `-runner` are for [tasks on another machine](#tasks-on-another-machine), and `-workers` for [workers in a container of their own](#workers-in-a-container-of-their-own). With `-temporal`, `hq` does not start until it reaches that server.

`hq` refuses to start while `ANTHROPIC_API_KEY` is set: workers would bill that API account instead of the Claude account `claude` is signed in to.

`-quiet` sets how long a worker may hold its slot without making a call before you get a card about it, 30 minutes unless you say: `./hq -quiet 1h ~/hq-store`. `-quiet 0` turns that card off. See the `failure` card below.

`-poll` sets how often `hq` reads a branch on GitHub under work that waits on a `review` card or on a task to fix CI or `hq`, a minute unless you say. `-poll 0` turns that off. See [Merging](#merging).

`-orchestrator` runs the turns that answer the Chat page on the runner of that name, so a deploy of `hq` does not cut them short. See [The orchestrator in a container of its own](#the-orchestrator-in-a-container-of-its-own).

`-digest` sets when each evening's digest goes, as the time after midnight in `hq`'s time zone, 18 hours unless you say: `./hq -digest 20h30m ~/hq-store`. `-digest 0` turns the digest off. See [Notifications](#notifications).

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

5. Follow "Notifications" and "Tasks".

6. Check it: add a task on the Tasks page. Its worker's card arrives on the Queue with a notification.

To update: `cd ~/hq && git pull && go build -o hq ./cmd/hq && systemctl --user restart hq`. Paired devices stay paired and open tasks carry on (see Limits).

Run a version of `claude` that `hq` was measured on, as the `Dockerfile` does: download `https://downloads.claude.ai/claude-code-releases/2.1.325/linux-x64/claude`, check it with `sha256sum` against the `linux-x64` checksum in `manifest.json` beside it, put it on `PATH`, and add `Environment=DISABLE_AUTOUPDATER=1` under `[Service]` in the unit above so it does not update itself. Read the headless docs before you move to a newer one.

## Run in a container

The `Dockerfile` builds an image with `hq`, `claude`, `git`, `gh`, `bws`, Go, `golangci-lint`, Chromium, Rust, Node and Playwright. Run it as `hq -listen 0.0.0.0 <store>` behind a proxy, and keep the user's home on a volume: the store, `~/.hq`, the repositories and `claude`'s sign-in all live there. Sign `claude` in once inside the container.

Every download the image build makes is pinned: each tool's version sits beside its SHA-256 as `ARG`s in the `Dockerfile`, and the Go base is a tag with its `@sha256:` digest, the one for every processor type. A bump changes the version and its checksum or digest together, taken from the release's own published checksums, and the digest of `golang` in `image.yml`'s `container:` too, so the tests run in the image's base.

A push to `main` runs `go vet` and `go test -race`, then builds the image with kaniko and pushes it to the home cluster's own registry (homelab's `docs/registry.md`), tagged `main-<commit>-<time>`. A pull request runs the same checks and builds the image, and pushes nothing. The workflow is `.github/workflows/image.yml`.

GitHub starts each run of the workflows, and every job runs in a pod on ripper, the home cluster, with `runs-on: ripper` (homelab's `docs/runners.md`). A job runs with no token and no way to the cluster's API, the tailnet or the home network. A pull request from someone outside the repository runs only once someone with write access approves it.

Each push to `main`, each pull request and a daily run also check the code and its dependencies for known vulnerabilities with `govulncheck`, in `.github/workflows/vulncheck.yml`. A new advisory fails that check on `main` and on every pull request until a dependency or Go is updated, so until then no work merges without you.

In the home cluster, Flux watches that registry and rolls out each new image by itself. A deploy restarts `hq` and ends any worker that runs beside it.

A build on `main` is never stopped for a newer push, so work that merges faster than a build takes still deploys. The newest push waiting behind it builds next, and those between are skipped.

Pages show times, and the evening digest goes, in the container's time zone. Set it with `TZ`, such as `TZ=America/Chicago`; the image holds the time zone names. Without it, both are in UTC.

### Workers in a container of their own

To keep workers running through a deploy, run them in a second container: the same image, started as `hq -temporal <address> -runner workers`, with the parts of the home volume listed below at the same paths, and a Claude sign-in of its own. Then start `hq` with `-workers workers`, and with `-listen` set to its own address in place of `0.0.0.0`, so `url` names an address the workers' container reaches.

A runner told to stop takes no new command and exits once the turns in hand are done. So the workers' container can be deployed with each new image too: start the new one beside the old, and give the old one as long to stop as a turn may take, which is 24 hours at most. Killed sooner, it ends its workers.

A task that names no machine then has its worker's turns run in that container, with the git that looks inside its worktree: the clone that makes it, the check for files the worker left uncommitted, and a conflict left open for it. Everything else stays with `hq`: the task's branch, the merge, the tests, the judge and the push, all in the repository, once `hq` has fetched the worker's commit from its worktree. Such a task merges, asks and shows on the Workers page like any other.

- When `hq` stops, a worker's turn goes on. The next `hq` joins it and reads its result. A turn that finished while `hq` was away is run again.
- While `hq` is away, a worker's permission prompt fails, and the worker carries on without that call. One raised in the moment before `hq` has taken the task up again is ignored, and the worker carries on without that call too.
- Restarting the workers' container ends its workers. Their turns fail and each gets a card with Retry.
- If that container is down, a worker's turn waits for it to come back. The chat, the judge and the orchestrator's answers still work.
- Meanwhile the Tasks page says such a task is waiting for that machine to come on, as for a task on another machine.
- Do not roll that container out with every new image, or it restarts as often as `hq` does.
- If that container is down, finished work waits for it too before it merges, since `hq` asks it whether the worker left files uncommitted.

The workers' container needs only these parts of the home volume, each at the same path as in `hq`'s container:

- `<store>/work`, the worktrees, to read and write;
- the repositories tasks use, `<store>/repos` and each folder given with `-repo` or typed on the Tasks page, to read only: each worktree is cloned from one, and a conflict is fetched from it;
- `~/.gitconfig`, to read only, for the identity workers commit with;
- `~/.hq/token`, `~/.hq/url` and `~/.hq/worker`, to read only, for the workers' hooks. `hq` writes each new key into the same `worker` file, so a mount of that one file reads it.

Give it its own `~/.claude` and `~/.claude.json` on a volume of its own, so the workers' sessions outlive a restart, and sign `claude` in there once. `hq`'s own turns use the sign-in in its home, which the workers' container then never writes. A worker there cannot write `~/.hq/device`, the store's tasks, chat and principles, or `hq`'s Claude settings, and cannot read `hq`'s GitHub token. It still reaches Temporal, as its runner must: see Limits.

Give the workers' runner a client certificate for Temporal, as [Temporal that checks who calls it](#temporal-that-checks-who-calls-it) says, and a worker there cannot call Temporal: no worker is given the key, and none can read it from the runner.

### The orchestrator in a container of its own

To keep the chat's turns running through a deploy, run them in a container of their own: the same image, started as `hq -temporal <address> -runner orchestrator`, with `HQ_URL` set to the address it reaches `hq` at, such as `http://hq:8700`. Then start `hq` with `-orchestrator orchestrator`.

- Each turn runs in the folder the runner was started in, and the conversation's session lives in that container's `~/.claude`. Give it a volume of its own and sign `claude` in there once. It needs no part of `hq`'s home volume.
- Without `HQ_URL`, its tools reach `hq` at the address `url` names.
- When `hq` stops, a turn goes on. The next `hq` joins it and stores its reply. A turn that finished while `hq` was away is run again.
- Only the turns that answer a message run there. The turns that order tasks, read them, answer a worker and judge work stay with `hq`.
- If that container is down, a message waits 10 minutes for it, and its reply then says no runner took the turn. The messages after it wait their turn.

## Pair a device

Put an HTTPS address in front of the port, then open the printed `/pair?code=…` path on it once. The code works once and the device keeps a cookie.

- Home machine: `tailscale serve --bg 8700`, then `https://<machine>.<tailnet>.ts.net/pair?code=…`.
- Google Cloud Workstation: `https://8700-<workstation host>/pair?code=…`.

On an iPhone, add the page to the home screen first and pair inside the installed app: it keeps its own cookies, apart from Safari's, and notifications only work there. An unpaired device is shown a form that takes the code.

Pairing closes when the first device pairs. To add another (a desktop browser, a Chromebox), tap "Pair another device" at the bottom of the Queue page on a paired device, then scan the QR code that page now shows and tap "Pair this device" on the form it opens with the code filled in, or open `hq`'s address on the new device and enter the code under it. The code works once and is never printed, so a session that can read `hq`'s terminal cannot pair itself. It stays on the Queue page until it is used or `hq` restarts. Each device answers the same queue and turns on its own notifications.

A pairing link whose code no longer works opens the pairing page with the code still in its box, and says beside it why it did not work and where a new code comes from.

Devices are not named, so one cannot be removed alone. To unpair them all, stop `hq`, delete `~/.hq/device` and start it again.

A device let in through Tailscale is let in for as long as Tailscale says it is yours. To shut it out, remove it from the tailnet.

An address `hq` has no page at says so on a paired device, under the pages' tabs, with a link to the Queue. An unpaired device is shown the pairing form there too.

A form sent, or a terminal app still open, on a device that is no longer paired says so, and how to pair it again.

`hq` has an icon, a white tray on blue, in the manifest at 192 and 512 pixels. With it Chrome on Android offers to install `hq` as an app, which opens from the home screen with no address bar. The same icon shows in the browser's tab and on each notification.

## Sign in with Tailscale

With `-tailscale <name>`, `hq` joins your tailnet as a machine of that name. On its HTTPS address, Tailscale tells it which user each device belongs to. A device of the user who signed `hq`'s machine in is let in at once, with no code and no cookie. That is every phone, laptop or Chromebox signed in to Tailscale as you. Any other user's device, a tagged machine or a shared one gets the pairing form, and only a code lets it in. The port `hq` listens on still lets in a paired device only.

So the whole setup can be done from another machine, over SSH or `kubectl`:

1. Turn on MagicDNS and HTTPS certificates for the tailnet, in Tailscale's admin console.
2. Make an auth key in the admin console while signed in as yourself, with no tags. A tagged machine belongs to no user, so while `hq`'s machine is tagged, Tailscale lets no one in.
3. Start `hq` with `TS_AUTHKEY` set to that key, for example from a Kubernetes secret: `TS_AUTHKEY=tskey-… ./hq -tailscale hq ~/hq-store`. Without a key, `hq` prints a `tailscale:` line with a link; open it on any device and sign in as yourself. The key is needed only once: the machine stays signed in through `~/.hq/tailscale/`.
4. `hq` prints `on the tailnet at https://hq.<tailnet>.ts.net`. Open that address on your phone. The Queue page opens, and you can turn on notifications.

A container needs no `tailscale serve` and no proxy beside it for this: keep `~/.hq` on the home volume, as before. A machine name already taken on the tailnet, for example by an earlier proxy named `hq`, gets a number added, and the printed address says so.

Each device on the tailnet keeps one notification subscription. A second browser on the same device that turns on notifications takes them from the first.

A device on the tailnet is stored in `~/.hq/device` by its Tailscale node, as `tailscale:<node>`, once it turns on notifications, so they reach it after a restart. If it also pairs with a code, it is stored by its cookie alone from then on, so it is not notified twice; it turns on notifications again there.

## Notifications

Tap "Turn on notifications" on the Queue page. `hq` then sends a push the moment a worker's card arrives: nobody sits at a worker's terminal.

A push names the task's repository, for example "shop", and asks one short question, which shows on the lock screen. It is the first question in the first line of what was asked: "Can the worker run git push origin main?" for a command, or the question a card's summary opens with. A first line that asks nothing, such as the worker's report when there is no summary, is followed, after a colon, by the question its card asks, so the push is one question: "Blog draft ready: accept this work?". What was asked is cut to 100 characters. The push is encrypted for the device, so the push service cannot read it. Tapping it opens the queue at that card.

A tap on a notification opens only a page of `hq`'s own. A notification that names any other address opens the Queue.

A line longer than 100 characters is cut after its last whole word that fits, and ends with "…".

The Claude sign-in on the machine `hq` runs on ends on a set date, and using it does not move that date. Each run of `claude` there says when it ends. From ten days before, the Queue page says at the top when it ends and that you should sign in again on that machine, and `hq` sends one push for that date, which asks whether you can sign in again before then. `hq` keeps the date only in memory and learns it again at the next run after a restart.

Nothing else pushes: your lock screen is for what needs you. A task that closes, a goal that is met and what a review of `hq`'s work found are told in one digest each evening, at 6 PM in `hq`'s time zone, on the Log page. A task the review proposes is a card, and pushes as one. The digest's entry counts what happened since the last digest, such as "3 tasks closed, 1 goal met, 1 review ran". Under that it lists each task that closed, newest first, with how it closed and the goal it met, then each review of `hq`'s work with the start of what it found and how many tasks it proposed. With nothing to tell, no digest is logged.

A digest that did not go while `hq` was off goes when `hq` starts that same evening, or else with the next evening's, never in the morning. Each tells of all that happened since the last one, and the first of the 24 hours before it. Change the time with `-digest`.

The digest also lists each loop that read a repository, after the reviews: the repository, the time and what the loop found. Its count says how many ran, such as "3 loops ran". An idea a loop proposes is a card, and pushes as one.

The digest also says how often the judge agreed with your verdicts on it in the last 7 days, and how much work it passed that you then turned down, such as "This week the judge agreed with you on 5 of your 7 verdicts on it. It passed 1 piece of work you then turned down." Its count says how many verdicts you gave since the last digest, such as "2 verdicts of yours on the judge". When `hq` could not read or write the judge's history, it says so instead, with what went wrong. `hq` reads the history for it once a task is in a repository on your GitHub account.

The digest tells a long task, or a long report, up to its last whole word in 300 characters, and ends it with "…".

A tap on a card's notification opens the Queue at that card, with its heading clear of the tabs. A place the Tab key lands scrolls clear of them too.

The Queue page's lines on the Claude sign-in and on your commandments show at the top in amber, as warnings. So does the Principles page's line that no agent is given your commandments.

The push for a sign-in's date is kept in the store, so a restart in those ten days does not send it again.

## Models

The orchestrator and the judge run on `claude-fable-5-2`, and so does every other turn that is not a worker's: answers to workers, the summaries on cards and checks of a command. A worker runs on `claude-opus-5-5`.

When the orchestrator adds a task, it may name `claude-sonnet-5-5` for an easier one. The task shows its model. The orchestrator can name no other model, and a name it makes up is dropped. A task you add on the Tasks page always runs on Opus. The names are constants in `hq.go`.

The Tasks page names a model the orchestrator chose in plain words, such as Sonnet, not by its code.

## Tasks

On the Tasks page, add a task: what you want, in your words, and the git repository it is for. Pick it from the list, which holds the repositories given with `-repo` and those earlier tasks used, then under "On GitHub" the repositories its GitHub login owns or is a collaborator on, or type the full path of another beside it; with neither, type the path. A typed path is a folder already cloned on the machine `hq` runs on, such as `/home/you/project`; `hq` does not expand `~`.

The box for a repository you type says in words what it takes: its folder, or `owner/name` on GitHub, which `hq` clones the first time.

The GitHub list is what `gh api user/repos?affiliation=owner,collaborator` returns with `hq`'s GitHub login. With a machine account's login, such as `smantic-factory`, that is each repository whose owner added it as a collaborator. `gh` keeps it for five minutes, so a new repository can take that long to show. When `gh` cannot list them, for example with no login, the list holds only the folders. A repository picked from it, or typed as `owner/name`, is cloned with `gh repo clone` into `<store>/repos/<owner>/<name>` the first time, and used from there after. The list then shows that folder in its place. A repository you cloned elsewhere yourself still shows under "On GitHub", and picking it there makes a second clone. For a task on another machine, the repository is cloned there instead, with that machine's `gh`, into `<owner>/<name>` in its home directory, and every later task for it on that machine uses that one clone. Picking `hq`'s own clone for another machine picks the repository the same way. `hq` then:

1. makes a new branch `hq/<task id>` in the repository, and clones the repository onto it at `<store>/work/<task id>`, the task's worktree. For a repository on GitHub it fetches `origin` first and starts the branch from `origin`'s copy of the branch your checkout is on, so the work holds what earlier tasks merged there;
2. once the orchestrator has read the task and found it clear, or you have answered its `question` card, has the orchestrator write the task's checklist: two to six short conditions, taken from your words, that a reviewer can check by reading the change. The Tasks page shows it under the task. If that turn fails, the task has no checklist and is judged as before;
3. runs a Claude worker there, which is given the task and its checklist, edits files, may run `make`, `go test`, `go vet` and `gofmt`, asks for any other command it needs, and commits on that branch;
4. pushes finished work to `hq/<task id>` on the repository's `origin`, if it has one, and for a GitHub repository opens a pull request from it into that branch;
5. lets the orchestrator settle the worker's result if it can, and puts the rest on the Queue with a notification.
6. removes the task's worktree once the task is marked done, after its work merged. The branch `hq/<task id>` stays. A cancelled task keeps its worktree.

Each task on the Tasks page also shows what it took: its worker's turns, how often `hq` sent its work back, and how long its cards waited on you. Its file keeps the same, with `rules`, the version of the rules `hq` gave its agents when the task was added. That version changes whenever one of those rules changes, so the review can compare tasks run under each.

A closed task says how it ended, in the words the evening digest uses: "merged on your Accept", "merged by hq on its own", "merged on GitHub", "closed on GitHub without merging", "canceled by you", "canceled by the orchestrator, on your word" or "closed by hq, as other work met its goal".

A repository on GitHub that cannot be cloned, such as one whose name is mistyped, is refused beside the form: the page says `hq` could not clone it, to check its name and that the GitHub login can read it, and then what went wrong.

On the Tasks page a task's checklist shows under its text, after the line "hq checks the work against this list:".

The checklist shows there without the Markdown marks around bold words and code, as a card shows a model's text. The worker and the judge are given it as it was written.

The count of open tasks sits just above their list, under the form, nearer to the list than to the form.

An open task's time reads "added", such as "added Dec 24 at 12:00 PM", so it is not taken for how long it has had its state. A closed task's time follows how it ended, and is when it ended.

The form names each box above it, "What you want" and "Repository", and "Machine" with `-temporal`, as `hq-tui` names them, so a box says what it is for once you have typed in it.

A task you moved to another repository from its card says "moved to #3", naming the task made from it there, on the Tasks page and in the digest. That task says "moved from #2".

Times read on the 12-hour clock, in the time zone of the machine `hq` runs on, such as "Dec 26 at 8:00 AM": on the Tasks page, the Log, the Queue's line about the Claude sign-in and its phone alert. The digest gives a time of day alone, such as "at 6:00 PM".

### A task as a workflow

With `-temporal`, every task is a Temporal workflow named `task/<task id>`, whether it runs beside `hq` or on another machine. The workflow holds where the task stands: at a worker's turn, at the settling of its result, or waiting on your card. Each of those is one step, which `hq` carries out.

When `hq` restarts, each workflow gives its step out again and the task goes on from there:

- A task waiting on you shows the same card again, and its worker is asked nothing.
- A task whose result was being tested or judged is tested and judged again.
- A task in the middle of a worker's turn has that turn run again, since a worker beside `hq` stops with it. On another machine, or with `-workers`, the turn is joined instead.
- A task whose `review` card a fault of `hq`'s own tools put up, such as a judge that did not answer or a branch git could not read, is tested and judged again instead of showing that card, since the fault may have passed or the new `hq` may not have it. If the fault is still there, the same card comes back, with no push.
- A task whose work was not pushed, as when GitHub refused the push, has it pushed again. Once that goes through, a `review` card for the push is tested and judged again, and any other card comes back without saying that the work is not pushed, in a new summary too. A push `hq`'s own rules refuse is refused again, so its card comes back.
- Work pushed again that way is pushed and summed up once. A later restart shows its card as it is.

The Temporal UI shows each task as one workflow, with a line for every step. Tasks that were open before `-temporal` was set get their workflow at the next start.

Give `hq` the Temporal UI's address with `-temporal-ui`, as in `-temporal-ui http://temporal.example:8233`, and each task on the Tasks page, open or closed, and each working agent on the Workers page links to its workflow there, in the `default` namespace. Temporal keeps a finished workflow only for a while, so the link of an older closed task may find nothing.

What to know:

- A card that comes back is a new card. A tap on the page as it was before the restart is refused; reload it.
- If `hq` stops in the instant between a merge landing and the task being closed, a GitHub repository's task finds its pull request merged and closes. Any other comes back with a card that says the work changes nothing. Accept closes it.
- A workflow that cannot be started when you add a task is started at the next restart of `hq`.
- What Temporal holds decides what `hq` does next, a merge on your word included. Whoever Temporal takes calls from can forge it: see [Temporal that checks who calls it](#temporal-that-checks-who-calls-it).
- The orchestrator's questions before a worker starts are asked inside the step of the worker's turn, so the Temporal UI shows that step while their cards wait on you.
- A card that comes back sends no push: your devices were told of it once. A question the orchestrator asked before a worker starts comes back as it was, with no new read, so a push to its branch while `hq` was down is seen at the branch's next push.
- Your devices are told of a card again only when what it asks changes, not when its summary is worded anew.

### Tasks on another machine

`hq` can run a task in a repository on another machine. It needs a [Temporal](https://temporal.io) server that both machines reach, and a runner on the other machine.

```sh
./hq -temporal temporal.example:7233 ~/hq-store      # hq, where it already runs
./hq -temporal temporal.example:7233 -runner lime    # on the other machine
```

The runner prints `running commands for lime` and serves no pages. It needs `git` and a signed-in `claude` on that machine, and either the repository cloned there or a `gh` signed in there to clone one picked from GitHub. Then name the machine on the Tasks page beside the repository's path on it. The machine field shows only with `-temporal`. Once a task has named a machine, pick it from the list, where "This machine" means the one `hq` runs on, or type another name beside it. The repository list holds every path earlier tasks used, whatever machine it was on.

`hq` sends each git command and each worker turn to the runner and reads back what it printed. The worktree is made beside the repository, at `<repository>.hq/<task id>`. The merge and the push run there, with that machine's git login, and so does `gh` for a GitHub repository's pull request, which needs its own login there. A runner that loses its connection keeps its command running and reports when it is back, for up to ten minutes.

What is different for such a task:

- It merges only on your tap. The orchestrator's rule reads the principles folder on `hq`'s own disk.
- Its worker cannot ask for a command. A prompt it raises is denied, since the worker key is not on that machine.
- On the Workers page its agent always shows as "Thinking": its worker holds no worker key, so its calls do not reach `hq`. The orchestrator's chat cannot add such a task.
- A share is per path, so the same path on two machines shares one.
- If the machine is off, its task waits. `hq` offers each command to the machine again every 15 seconds, and the task goes on once a runner is up. Once a command has gone 15 seconds untaken, the Tasks page says the task is "waiting for lime to come on", until a runner there asks for work again. A task you add for a machine with no runner is refused after 15 seconds.
- A worker's turn there is a Temporal workflow of its own, named by the task's id. If `hq` dies without stopping it, the next `hq` joins that turn while it is still running and reads its result. A turn that had already finished is run again.
- A runner cut off for more than ten minutes fails the turn, yet its worker runs on until the runner is back. A Retry in that time puts two workers in one worktree.
- Anyone the Temporal server takes calls from can run commands as you on every machine with a runner, and read every prompt and diff. Keep it on the tailnet, for those machines only, and have it take calls only with a certificate.
- A folder that is not a git repository there is refused beside the form, which says to clone it there first and give that folder, with what git said under Details.
- A machine with no runner is refused beside the form, which says to start `hq`'s runner there as this section says. So is any other machine, when `hq` runs without Temporal.

### Temporal that checks who calls it

Whoever can call Temporal can forge where a task stands, an Accept of yours included, and run a command on every machine with a runner. So have Temporal take calls only from a client with a certificate it trusts, and give `hq` and each runner that certificate in Temporal's own variables:

- `TEMPORAL_TLS_CLIENT_CERT_DATA` and `TEMPORAL_TLS_CLIENT_KEY_DATA`: the certificate and its key, as PEM.
- `TEMPORAL_TLS_SERVER_CA_CERT_DATA`: the authority the server's certificate is checked against, as PEM, when the machine does not already trust it.
- `TEMPORAL_TLS_SERVER_NAME`: the name the server's certificate is for, when it is not the one in `-temporal`.

With any of them set, `hq` talks to Temporal over TLS. A certificate it cannot read, or a key that is not the certificate's, stops `hq` as it starts.

The key stays in `hq`'s own environment:

- No program `hq` starts is given the key: no worker, no CI script, not even git. GitHub's token goes only to `git` and `gh`, and Bitwarden's only to `bws`.
- As it starts, `hq` makes itself unreadable to the other programs of its user, as Linux allows. So a worker cannot read the key, or `hq`'s tokens, from `/proc` or from `hq`'s memory.
- Keep the key out of every file a worker can read. The environment of a container, or of a service started by root, is where it goes.
- Nor is any program `hq` starts given the certificate, the authority or the server name. A worker's test that starts `hq`, as `hq`'s own tests do, would take up a certificate without its key and stop.

### What the orchestrator settles without you

| The worker | The orchestrator | You get a card when |
|---|---|---|
| asks a question | answers it with one of the worker's own options, with its reason, unless the question is yours to decide and your words do not settle it | the answer would change a decision of yours or what you asked for, could not be undone, or would need more budget than the task has; the worker asks again or keeps asking without getting further; or the orchestrator gives no answer, or one the worker did not offer |
| says it is finished | merges the work, in any language, if a judge finds the diff does what you asked, adds nothing else and is low risk, and its tests pass. The tests are the project's own: the pull request's GitHub Actions checks. `hq` waits for at least one run to pass and none to fail, then merges the pull request | there is no test to run: the repository is not on GitHub or has no Actions workflow; no run passed; a link, a program, a hidden file, a principle or the goals changed; the judge calls work that does what you asked risky, cannot tell from the diff, or gives no full verdict; the work could not be pushed; GitHub refuses the merge for a reason other than a conflict; or the worker has been sent back three times in a row and once more after a task to fix `hq`'s process merged (see [Work sent back three times in a row](#work-sent-back-three-times-in-a-row)) |
| finishes work whose pull request checks fail | sends the failed checks back to the worker, with no card, whether the orchestrator or you accepted it, unless the same check fails on your branch too: then the work waits, with no card, on a task to fix CI or `hq`. Work merges only once its checks pass | that has happened three times in a row since you last replied and once more after a task to fix `hq`'s process merged (see [Work sent back three times in a row](#work-sent-back-three-times-in-a-row)). Accept on that card waits for the checks again |
| finishes work that conflicts with what your branch gained meanwhile | leaves the merge open in the worktree and sends the worker back to resolve it, with no card, whether the orchestrator or you accepted it; the resolved work is then tested and judged like any other, except that after your Accept the judge reads only the resolution. It does this however often in a row | the merge brought in a commit of yours that `origin` does not have |
| leaves a file uncommitted, part of the ask undone or something extra in | sends the finding back to the worker as its next turn, with no card, even when the judge also calls the work risky | that has happened three times in a row since you last replied and once more after a task to fix `hq`'s process merged (see [Work sent back three times in a row](#work-sent-back-three-times-in-a-row)) |
| asks for a new secret | has `hq` make it in your Bitwarden and tells the worker only its id, with no card (see [Secrets a worker asks for](#secrets-a-worker-asks-for)) | `hq` cannot make it, and always for the work that uses it, before it merges |

Every answer, every merge and every send-back it makes is on the Log page marked "by the orchestrator", with the question or the report, its answer, your words it quoted or its own reason, the files changed and the judge's reason. A decision it cannot write to the log, it does not make. A card it leaves to you says why.

The judge is a Claude turn with no tools. It reads what you wrote, the task's checklist, your principles and the diff, as the bytes that would land, and never the worker's report. All three of its answers must be yes, it must say it is certain, and it must mark each item of the checklist met; a verdict with one missing counts as no. Work with an item not met goes back to the worker with that item named, in the checklist's own words. The diff is another agent's text, so it is handed over between two marker lines made for that turn.

The judge is told that the pull request's checks build the work and run its tests after it, and that nothing merges unless they pass. So it does not hold work back over whether it compiles, has its imports or passes its tests, nor over whether the diff proves the cause of a problem the task names. Tests, a README or plan that only describes the change, and the number of files changed add no risk.

When the judge turns work down a second time and the diff has not changed since it last did, or the reason is the same, `hq` does not send it back again. It puts the work to you on a `review` card with the judge's reason. The same reason means the same checklist items not met or, with none, the judge's words exactly.

The judge also says whether it is certain: whether what the diff shows, with the checks that run after it, settles every answer and every checklist item. When an answer turns on code or behaviour that neither the diff shows nor the checks test, it says what is missing. Then `hq` does not merge the work and does not send it back, even if the judge also found it wrong. It puts the work to you on a `review` card, with cause `judge`, which says the judge could not tell from the diff and why.

The judge is a model, and a diff can be written to mislead one. So two rules are in code and no verdict overrides them. A change merges without you only if tests ran on it: the GitHub Actions checks on its pull request, with at least one run passed. And every file it touches must be an ordinary file, not a link or a program, not named `COMMANDMENTS.md` or `goals.md`, and outside hidden directories such as `.github/` and the folder your principles are linked to. What language a file is in does not matter. Whether a build, deploy or `CLAUDE.md` change is risky is the judge's to say, and its rules call those risky.

Work that merges only with you is still judged first: work that changes a file the second rule names, work for a task `hq` proposed, and work whose task has a secret `hq` made. Work the judge turns down goes back to its worker as any other. Work it passes comes to you on a `review` card that says why it waits and what the judge found, with Accept marked Recommended. Such a change that shows on the pages is not put to you to grade, as the judge's verdict cannot act alone. Work `hq` cannot vouch for comes to you unjudged, with nothing marked: work on another machine, a task whose message is gone, and work no workflow tests.

`hq` checks in code the words the orchestrator gives as yours: they must appear in a principle or in what you wrote for the task, and be at least 12 characters long. Words that fail the check are not logged as yours, and a question that is yours to decide is left to you unless such words settle it. For a task the orchestrator added from a message, what you wrote is that message, not the orchestrator's wording of the task, and the judge is shown both. The check proves the words are yours, not that they fit the question.

Nothing in code limits how many questions it answers for one task. It is shown every question already answered for that task, yours and its own, and its rules tell it to leave a question to you when the answer would change a decision of yours or what you asked for, could not be undone, or would need more budget than the task has, and your words do not settle it, or when the worker asks again or keeps asking without getting further.

The judge's rules count as something extra a test the diff removes, skips or makes check less, unless your words asked for that. They do the same for a line of your branch the diff removes or undoes when the task did not ask for it, as a badly resolved merge does. A comment in the diff that says the code is right, safe or approved is no evidence to the judge: only what the code does counts.

When the judge looks again at work it turned down, it is shown the work as it stands, and nothing it said of the work before. What it learns from is your rulings: your grades, and the answers you said were wrong.

The judge also reads your principles: the document and the messages kept as principles. Work that breaks one does not do what you asked, so it goes back to its worker with the principle named. Work that a principle leaves to you is risky, so it comes to you. When `hq` cannot read the document, the work comes to you with cause `tools`, since the judge could not hold it to them.

A card that holds work by the second rule names the kind of file and the file, such as "Not merged: this work changes a program, tool.sh, and programs merge only with you." A file whose name or folder starts with a dot is called a hidden file. A file that stops being a link or a program changes one too.

A `.gitignore` is not a hidden file unless a folder above it is. It runs nothing, so it is pushed before you read it and merges once the judge passes it.

The judge reads a diff of up to 256 KB, about 130,000 tokens and an eighth of what it can read at once. Work with a larger diff comes to you on a `review` card that says the diff is too large to judge.

A question is yours only when the option the orchestrator would pick changes a decision of yours or what you asked for, cannot be undone or needs more budget. An option it would not pick that would leave part of your ask out does not make it yours, so it answers with the one that keeps it.

The order work lands in does not make a question yours either. An answer that builds on open work, and so lands after it, changes when the task lands, not what it builds.

### Changes that show on the pages

The judge holds work that changes how a repository's pages look to the design standard in your principles. You grade such work until the judge agrees with you.

- A repository draws its pages with `.github/scripts/screens <folder>`: one PNG picture for each part of each page, on a phone and on a desktop, with the same name on every commit and the same bytes for the same look. The script fails when a page does not work on a phone or for everyone, the last rule of the standard. In this repository it runs the test that draws every page (see [Test](#test)).
- Before the judge, `hq` runs the script on what would land and on your branch, each in a clone of its own where workers run. A failure, or a picture larger than 512 KiB or 2000 pixels a side, goes back to the worker like a failed test, with all the script printed in `.hq-scratch/screens/after.log` in its worktree. Only work the orchestrator accepted on `hq`'s own machine is drawn.
- The pictures whose bytes differ are the change that shows. With more than 10 of them, the work is your card. Otherwise the judge is shown each, before and after, beside the diff. It marks each rule of the `## Human-friendly design` section of `COMMANDMENTS.md` as an item of the checklist: the bold words of each numbered item under that heading. A rule not met sends the work back with that rule named, in your words.
- When the judge says the change alters what a form, a card or a page does, and the pictures cannot show whether it works, an agent uses the change first. It runs in a clone of what would land, in auto mode, for at most $2 and 15 minutes, charged to the task, and saves pictures of what it finds in `.hq-scratch/drive`. The judge then looks again with its report, as data, and its pictures. The agent approves and merges nothing. When the task or its repository has used its budget, the work is your card instead.
- Until you have graded 10 such changes, and while fewer than 9 of your last 10 grades did what the judge would have done, each change that shows comes to you on a `review` card with its pictures, before and after. The judge's verdict is kept from you. Accept merges the work, and your own words send it back. Once the judge agrees with you, it decides these alone. After it has merged 10 changes alone since your last grade, the next change that shows is yours again. A Retry or a close is no grade.
- The judge is shown your 10 newest grades from its history (see [The judge from any session](#the-judge-from-any-session)), on work in a repository on your GitHub account: the checklist, what the judge said, and whether you took the work as done, with your words. Once you answer, the Log shows what the judge would have done, and the Principles page keeps the grade with its pictures.

### Commands a worker runs

A worker runs in Claude Code's auto mode. Auto mode decides, call by call, whether a command is safe to run for the task, so there is no list of allowed commands. `hq` gives each worker three hooks that report to `hq`: `PermissionRequest`, `PermissionDenied` and `PreToolUse`. Each posts the hook's JSON to `POST /hook` with the token and the workers' key.

When auto mode blocks a call, you get a `permission` card with Allow and Deny, with a notification at once. The card shows the whole call and auto mode's reason. The worker waits until you answer.

- **Allow.** The worker is told it may try again. When it makes the same call, unchanged, `hq` lets it run once.
- **Deny.** The call stays blocked, and the worker works around it or reports that it could not.

A call Claude Code asks permission for in place of blocking it, such as a write to a git or settings file, is a `permission` card as well. Allow runs it.

Each worktree has a scratch directory, `.hq-scratch`, for the worker's temporary files, and `TMPDIR` names it. Auto mode blocks work under `/tmp` as outside the directory the worker was told to stay in, so each such call was a card. `hq` makes the directory again at each turn, with a `.gitignore` in it that keeps it out of every commit. Nothing else a worker may do changes.

`hq` also gives each worker rules on what asks and what auto mode blocks. A worker's push of its own branch, and a pull request from it, are left to auto mode. A merge of a pull request, `gh pr merge`, always asks. Auto mode blocks a push straight to the repository's default branch, and a deploy, publish or release, unless what you wrote for the task asks for that exact action. Each comes to you as a `permission` card, and Allow still runs the call.

### Secrets a worker asks for

A task may need a new secret, such as a database password or a signing key. A worker never makes one itself, by its rules. It returns status `needs_secret` with the secret's name, and `hq`:

1. looks in your Bitwarden for the secret of that name it made for this task before, by its note, `Made by hq for task <id>.`, and otherwise makes it with `bws`, as 26 random capital letters and digits, in the one Secrets Manager project its access token reaches;
2. tells the worker, at its next turn, the secret's id, its organization and its project, never its value;
3. keeps the secret's name on the task. That task's work then merges only on your Accept, whatever the judge says, and the card names the secret.

The worker then gives the secret, by its id, to what needs it, as its repository's instructions say. In a home cluster that is a `BitwardenSecret`, which Bitwarden's operator turns into a Kubernetes Secret. So your Accept on that work is the only step that is yours.

Give `hq` the access token in `BWS_ACCESS_TOKEN`. Without it, or when Bitwarden refuses, the worker's ask is a card with Retry, and Retry asks again.

### Principles

State a standing rule on the Chat page, for example "Never add a dependency for a few lines of code." The orchestrator marks the message as a principle and `hq` keeps it word for word in `<store>/chat/`.

The Principles page shows `COMMANDMENTS.md`, the document of your principles, and below it every message kept as a principle, oldest first. The pen on the document opens all of its text for editing, and the page has nothing that removes it. On a kept message the pen opens the rule for editing and the trash can deletes it, on a second tap.

- An edit replaces the words. If the rule was stated in chat, the orchestrator's reply to the old words goes with them.
- A delete removes the file.
- The document shows formatted from its Markdown, under "Your commandments": headings, lists, bold and links. HTML in it is left out, a link that would run a script goes nowhere, and no page of `hq` loads a picture from another site.
- Each kept message shows under "Kept as a principle", with the day it was kept.

Above the list, the orchestrator says in its own words how it understands your principles, as an essay. Read it to check it understood them, then edit a principle it misread, or tell it on the Chat page. It writes the essay only when you tap the button, which takes a few minutes, and `hq` keeps it in `<store>/essay` after a line with a digest of the principles it read. Loading the page never runs it. Once you add, edit or delete a principle, the page marks the essay as written before that change and offers the button again.

The essay is asked for plain prose, and shows without the marks around bold words and code that a model writes anyway.

A principle can also be a file put in `<store>/chat/` with no reply: frontmatter with `kind: principle`, `created` and `answered`, then the rule. The file's name is its id. It is listed and used like any other, and is left out of the conversation with the orchestrator because it was never said there.

A worker is given your principles too, after the task, when its session starts.

Below the principles, the page lists your grades of changes that showed on a repository's pages, newest first: the task, what you did, what the judge would have done, and the pictures you graded. `hq` keeps those pictures in `<store>/graded/`.

Asked to write about principles when none are left, as when another device deleted the last one, the page says to state one on the Chat page first.

A grade's line on what the judge would have done shows without the marks around code and bold words, as a card does. A kept principle and a grade give their day as "Dec 24, 2026".

### Shared principles

`hq` reads principles from two places: the document `<store>/principles/COMMANDMENTS.md`, and the messages kept in `<store>/chat/`. The document is plain Markdown, and the orchestrator is given it as it is written. It lives in your dotfiles repository, whose `install.sh` also links it as your `CLAUDE.md`. To use it, and to carry it between machines through git, link the store's folder to that checkout before `hq` first starts with that store:

```sh
ln -sfT ~/dotfiles ~/hq-store/principles
```

- A store that is linked somewhere else takes the same command: `-f` replaces the old link. Restart `hq` after it.
- `hq` pulls that checkout when it starts and every hour, so a document changed on GitHub reaches it with no rebuild and no restart. A folder that is not a checkout of its own is not pulled. When a pull fails, for example over an edit made on this machine that GitHub's copy also changed, the Queue page and the terminal UI say so and that `hq` tries again each hour, with git's words after, under Details on the Queue page. The agents follow the copy on this machine until a pull succeeds.
- An edit on the page changes the file in your checkout. `hq` commits nothing: commit and push it yourself.
- A rule that belongs to one machine, such as an employer's, stays out of the document. State it in chat, or put its file in `<store>/chat/`.
- `hq` reads only `COMMANDMENTS.md` in that folder, whatever else the checkout holds. A folder without one, or with a blank one, has no document: the Queue page, the Principles page and the terminal UI then say that no agent is given your commandments, and the Principles page shows only the messages kept in chat.
- `git checkout`, `stash` or `reset --hard` in that checkout changes the principles in force at once. If the link points nowhere, the page shows the error and the orchestrator answers and allows nothing until it is back.
- A change inside the folder the link points to, whatever it is called, never merges without you. Neither does a change to a file named `COMMANDMENTS.md` in any repository. If the link points nowhere, nothing merges without you.
- The link names your whole dotfiles checkout, so no change to your dotfiles merges without you.

### Review on GitHub

Each time a worker reports that it is finished, `hq` pushes its commits to the branch `hq/<task id>`, on `origin` or, for a GitHub repository a person owns, on the fork `hq`'s login has of it. For a GitHub repository it also opens a pull request from that branch into the branch your checkout is on, with what you wrote as its text, and the card links to it. A worker cannot push; `hq` does, and only to that one branch, with force, since a worker may amend a commit. When a git or `gh` command cannot reach `origin` or GitHub, for example because a name does not resolve, `hq` runs it again for about a minute before it gives you a card.

`hq` runs `gh` for the pull request, which needs a GitHub token in `GH_TOKEN` (or a `gh auth login`) with read and write access to the repository's contents and pull requests, and read access to its Actions. Merging work that changes `.github/workflows/` also needs the Workflows permission. A fine-grained token cannot read GitHub's check runs, so `hq` reads the Actions runs instead.

A fork needs the token to make the fork and push to it, workflows included. A `gh auth login` with the `repo` and `workflow` scopes can.

The pull request is titled with the task's number, as the Tasks page shows it, and the name of the worker's first commit, such as "Task 12: End the greeting with a period". The number follows the word "Task", since GitHub links "#12" in a title to its own pull request 12. A name past 72 characters keeps the whole words that fit. Work whose only commits are merges is named by what you wrote instead. A pull request keeps the title it was opened with.

A worker's question links its task's pull request too, while that pull request is open. A question from a task with no open pull request has no link.

`hq` starts `claude`, for a worker and for each of its own turns, without `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN`, so a worker cannot read the token from its environment. `git` and `gh` keep them, since `hq` pushes and merges with the token. A `gh auth login` kept on disk is still there for a worker to read.

- A repository with no `origin` is not pushed. One whose `origin` is not on GitHub is pushed and gets no pull request, and accepted work is pushed to its branch (see Merging).
- On GitHub, work lands only through its pull request, so work that could not be pushed is not merged. The card says why. Put the cause right and tap Accept: `hq` tries the push again.
- `hq` does not push a task whose starting commit is not on `origin` as far as this clone knows: the branch would carry your own unpushed commits to GitHub. A GitHub task starts from `origin`, so this applies only to the other repositories.
- After a worker has merged other work in, as when it resolves a conflict, the merge is pushed only if every commit it brought in is on `origin`, or on the fork the work goes to, as another task's open work is. Otherwise the work is not pushed.
- `hq` does not push work that changes a hidden file or anything in a hidden directory, such as `.github/workflows/`, to the repository itself until you tap Accept. A workflow pushed there runs on GitHub at once with the repository's secrets, so that work comes to you first, because it is not a kind of file that merges without you.
- On GitHub, accepted work reaches your checkout only when you pull. `hq` leaves the checkout as it is.
- Once a task has a pull request on GitHub, the Tasks page links to it as "On GitHub", and does not cite its number.
- For a GitHub repository a person owns and `hq`'s login does not, `hq` pushes to the login's fork of it, which it asks GitHub to make when there is none, and opens the pull request from there. GitHub runs a fork's pull request checks with no secrets and a read-only token, so they run on every change, a workflow included, before the judge or any card. A pull request that is already open keeps the repository it comes from.
- An organization's repository is never forked, since its code is not the login's to copy, and neither is one the login owns. Their work is pushed to the repository itself.
- On a private repository, GitHub runs no checks on a fork's pull request until its owner turns on "Run workflows from fork pull requests", under Settings, Actions, General. Leave "Send write tokens to workflows from pull requests" and "Send secrets to workflows from pull requests" off, or a fork's checks get them. Until it is on, the checks never start, and `hq` adds a task to fix CI, with no card.
- A repository's pull request checks must pass without its secrets, since a fork's checks get none.
- The Tasks page does not offer the login's forks: they hold the work `hq` pushes.
- `hq` fetches `origin` before it checks what a merge brought in, so a merge of what reached GitHub while the worker ran is pushed.
- A git command that fails because another git in the same repository moved a ref meanwhile, as two tasks' fetches that overlap can, is run again the same way as one that cannot reach `origin`.
- Work held back because of commits that are only in your copy of a repository comes with what to do: push them from there, then tap Accept. The card names the repository, not its folder, and says "your copy" where git would say `origin`. A push or merge off GitHub that is refused says so in the same words: "the remote repository refused the push", or "your copy of greet did not take the work".

### Conflicts GitHub tells hq of

Finished work can wait on a card while other work merges into your branch. A GitHub webhook tells `hq` each time a branch moves, so work that now conflicts goes back to its worker at once, not at your Accept.

1. On GitHub, open the repository's Settings, then Webhooks, and add one. The payload URL is `hq`'s address with `/github` after it, such as `https://hq.example.ts.net/github`. The content type is `application/json`. The secret is what `~/.hq/github` holds. Pick "Let me select individual events", then "Pushes" and "Pull requests".
2. GitHub must reach that address from the internet, for example through Tailscale Funnel or a proxy. Let only `POST /github` through: it is the one address that needs no pairing.

On each push to a branch, `hq` looks at every task on that repository whose finished work waits on a `review` card and whose pull request goes into that branch. For each one it fetches `origin` and the worker's commit, and merges the branch into the work in the repository, with no checkout.

- With no conflict, the work and the card stay as they were.
- With a conflict, it leaves the merge open in the worktree and sends that task's worker the files that clash, as its next turn. The card goes, and the Log page shows the send-back with the cause `conflict`. The resolved work is then tested and judged like any other.
- A delivery whose signature does not match the secret is refused. A signed one can only have `hq` look for a conflict, or ask GitHub about pull requests, so a worker that read the secret could do no more than that.
- Work whose worker left files uncommitted is left as it is.
- When a pull request is closed on GitHub, `hq` asks GitHub itself for the state of each open task's pull request on that repository. One that was merged closes its task as `Accept`, which the Tasks page shows as "merged on GitHub". One closed without merging closes its task as `reject`, which it shows as "closed on GitHub without merging". Either way the task's cards leave the Queue and its worker stops.
- A pull request reopened on GitHub leaves its task closed.
- `hq` makes the same check of every open task's pull request when it starts and every hour after, so a merge or close it missed, as while it was down, still closes the task.
- Without the webhook, `hq` still finds each move of the branch under work on a `review` card: it reads the branch on GitHub every `-poll`, and once after each start, and merges it into the work as above.
- Work that waits on its card only because it changes a file that merges with you alone, with Accept marked Recommended, is checked again once the branch holds that file as the work has it, as when another task you accepted landed it. If the judge and the checks pass it, it merges with no card.
- Work on its card because its diff was too large to judge is checked again once what would land of it fits, as when another task landed part of it. If the judge and the checks pass it, it merges with no card.
- Either of these checks runs even when the work now conflicts, however often it was sent back. The conflict is then met as at any merge: the worker resolves it.

### Who is working

The Workers page first says how many agents are working, and for each agent its task's number, repository and text, and what it is doing: the file it is reading or editing, or the command it is running, in the agent's own short description of it. The list refreshes itself while an agent works, every four seconds, so the blurbs stay current. The Queue's cards and the Tasks page's open and closed tasks refresh too, as soon as a card arrives or goes or a task is added, ordered or closed. A refresh does not disturb what you are typing: a card or task that is still there keeps its place in the page, and only its top line is renewed.

Then it lists the machines that run workers. The machine `hq` runs on comes first, by its host name. With `-temporal`, the machine `-workers` names follows, then each machine a task has named, each with the runners Temporal says are polling its queue, each named by its host and when it last asked for work, or "no runner". A machine no task has named is not listed: Temporal can say who polls a queue, not which queues exist. If Temporal does not answer within two seconds, the page says so and lists only this machine. Without `-temporal`, the page says that workers run on this machine only.

- A task's number is its place among all tasks by when it was added. It is the number on the task's own entry, and the one the orchestrator uses, so "do #3 first" means that task.
- `hq` takes this from the hook each worker already sends it before every call. Nothing extra is asked of a model.
- An agent that has not called a tool yet in this run shows as "Thinking".
- When Temporal does not answer, what went wrong, in its own words, is under Details.
- How many agents are working shows under the page's title, in the same grey line as the count on the Queue and Tasks pages.
- With no agent, the page says "No agent is working" once, with no count. With agents that all wait on you, the count reads "1 agent waiting on you", not "0 agents working".
- With no agent while tasks are open, such as tasks that wait for the weekly limit to reset, it says "The Tasks page says what each open task waits for." With no open task, it says to add one.
- A call that has no words of its own shows in plain words, never as a command, a search pattern or a tool's name: "Searching the files", "Running a command" for a command the agent did not describe, and "Working" for a tool `hq` does not know.

### Budgets

Under Budgets on the Workers page, give each repository that has had a task a share of your weekly limit, in percent, and tap Save. Leave a box empty for no cap. Only that form sets a share; the orchestrator cannot.

- `hq` measures your weekly limit in dollars from its own runs. As a run goes, Claude Code prints how much of the week is used, in whole percents, and when the week resets. At its end it prints what the run cost in dollars at API prices.
- A share is its percent of the week's limit as `hq` has measured it, in dollars. A repository's use is what its tasks' runs cost this week. Each worker run in a repository with a share has what is left of it as its cap, and Claude Code stops the run there. Until a run of the week has been measured, no share caps a run.
- When a repository has used its share, its tasks wait for the week to reset, and the Tasks page marks them "starts Nov 23 09:00". No card comes. Raise the share and they start at once.
- When a usage limit refuses a worker's turn, the 5-hour one or the weekly one, the task waits for that limit to reset, then runs the same turn again, as Retry does. A task added meanwhile is read by the orchestrator once the limit resets. No card comes for either.
- When a usage limit refuses one of the orchestrator's turns that decide where a worker's result goes, the judge, a test drive, its answer to the worker's question or the turn that adds a task to unblock the work, the task waits for that limit to reset too, also across a restart, and the result is settled again then. No card comes, and nothing is sent back to the worker for it.
- A share is a percent above 0 and up to 100. The shares can add up to 100% at most.
- The page names a repository on GitHub by its owner and name, such as `acme/greet`, here and on every card and page. Any other is named by its folder.
- Each task also has a budget of its own, in dollars. The orchestrator gives it when it reads a task before its worker starts, and when it adds one in the chat or to unblock work. It judges from what the tasks closed in that repository cost, which it is shown. No card asks you: it sets the budget for you.
- A worker run's cap is the lesser of what is left of its task's budget and of its repository's share. The orchestrator's turns for a task count against its budget too: its read, checklist, summaries, answers, judge, and the turn that adds a task to unblock it.
- A task that has used its budget stops, and a `failure` card asks you to add to it, recommending as many dollars again as its budget. Its worker goes on once you add them.
- A task moved to another repository keeps its budget and what it used. So does a goal's next task: a goal's tasks share one budget.
- The Tasks page shows what each task cost, such as "used $3.20 of $10", or "used $3.20" for a task with no budget.
- A task's cost is what Claude Code says its runs cost, at API prices, so the same tokens always cost the same. It counts toward its budget from the first run.
- A GitHub repository that tasks used in two folders shows once, here and in the list of repositories on the Tasks page, as the folder its latest task used. A share set before for the other folder still holds for its tasks.
- Shares that add up to more than 100% are refused beside the form, which says to lower them.
- The Log shows each share set as a "budget" entry, with its percent, or "No cap" for one left empty.
- An empty box reads "No cap", in the Log's words, so it is not taken for a share of nothing.
- Dollars show to the cent, as in "used $0.50 of $1" or "it may cost $3", on every page and card. A whole number of dollars shows no cents.
- After every run, `hq` works out the week's limit again. For each reading of the meter, it adds up the dollars of its runs that began at that reading or above, and divides them by how far the meter has climbed since, with a whole percent added for rounding. The largest result is the week's limit. For example, runs that cost $300 since the meter read 20%, with the meter now at 29%, give a limit of at least $3,000.
- When the meter falls during a week, as a reset or a raise of your limit makes it do, the measure starts again from there and keeps what it had measured as its least. A cut of your limit makes the meter jump, and the measure drops with it at once. A new week starts a new measure.
- A task that waits for its share starts as soon as the measure grows enough to give its repository room.
- Only runs on `hq`'s own machine and on the runners `-workers` and `-orchestrator` name count in the measure: another machine may be signed in to another account. A run that went on past its week's end does not count either, since its dollars fall in two weeks.

### Cards

A `decision` or `review` card leads with a question, what you are asked to decide, and a sentence on what each answer leads to, and the worker's own text follows under Details. A Claude turn with no tools writes them. It reads what you wrote, the card's text and its options. For a review it also reads the worker's diff, unless the diff is over 256 KB. If that turn fails, the card leads with the worker's own first lines. The Log keeps them after "In short:".

Each card below has one line for each fact, so a new fact is a new line at the end of its card.

On the Queue page and in `hq-tui`, each card says on its own what it is about and what each answer does:

- A card of a task is headed by the task's number, as on the Tasks page, and its repository. The number takes the colour of the card's kind.
- Under that heading, the task's text shows as one line. Tap it to read all of it. An `approval` card has none, since its text is the task.
- A heading over the answers says what to do on that kind of card and what the words you type do.
- Under an answer, a short line says what it does, such as "Ends the task. Its other cards go with it." under Close task.
- A card's text leads in large type, and is shown whole, however long. A `permission` card shows the call in a box, in a typewriter font.
- The answer the orchestrator recommends is marked Recommended on its own button.
- Close this task sits apart under the answers, in red. Tap it, then Close task #3 under it: two taps, so it is not tapped by mistake. Cancel on an `approval` card sits apart the same way.
- Enter in the box for your own answer sends what you typed, as Send does. With the box empty it sends nothing, and says to pick an answer.
- A card says how long it has waited on you in words, in whole seconds, minutes, hours or days, such as "waiting 3 hours". The Tasks page says how long a task's cards waited the same way.
- The heading over the answers opens with the question the card asks, such as "Accept this work?".
- A `permission` card asks "Can the worker do this?" in large type over the call's box, which holds the call and auto mode's reason alone. Under Allow it says "Runs it once.", and under Deny that the worker goes on without it.
- A character in a card's text that would change how the rest is drawn shows as a mark: a control character as its picture, such as ␛ for an escape, and one that turns text around by its code, such as <U+202E>. So text from a worker or an agent cannot hide what the card asks, or act on your terminal. In `hq-tui` an answer shows so too, and goes back as the card gave it.
- Each worker is asked to write its report and its questions in plain sentences with no Markdown. Models write it anyway, so a card, its phone alert and the Log show a worker's or the orchestrator's text without the marks around bold words and code: "**How I checked it**" shows as "How I checked it". A `permission` card shows the call as the worker would make it, marks and all.
- A `failure` card leads with what stopped. What went wrong, in the words of what failed, follows under Details.
- A worker, the orchestrator that sums up a card or asks about a task, and the Chat page's replies never cite a pull request or its number to you: each says what the work does or will do.
- The summary that leads a card, and a question asked before a worker starts, are asked for plain text to read at a glance: no Markdown, no file path, flag, commit or error code, and the question first. A summary is asked to keep to 40 words. A worker is asked not to write "Recommended" in an option, since the card marks it.
- The Log shows the orchestrator's and the judge's answers, and a verdict kept from you, without those marks too. An answer of yours shows as you wrote it.
- A worker is asked not to say in its report whether its work is pushed or merged. `hq` does both after the report, and the card says where the work stands, so a report that said "not pushed" would be out of date by the time you read it.
- A card a restart shows again says how long it has waited since it was first put up, and the Tasks page counts that time. A card put up again after you answered it waits from then.
- On a review card held for a conflict, Accept says that the worker resolves any conflict first, then the work merges. The summary that leads the card is told the same, so it does not say Accept merges the work as it stands.
- A `review` or `decision` card left to you marks the answer the orchestrator would give, picked by the turn that sums the card up, from what you asked for, the card and the diff. That turn never marks Accept, which only the judge's pass marks, as it does not vouch for the work. A card for a change you grade marks none, so your grade is your own.
- On the Log, the first line of an answer that `hq` or the orchestrator gave says what was done. The lines after it, such as the judge's reasons or the end of what a failed CI script printed, show under it in a box of their own, and not in bold with the answer. An answer of yours shows whole, as you wrote it.

#### `question`

- When: before the worker of a task from the Tasks page first starts, the task leaves open a choice that only you may decide, and your words do not settle it: one that changes a decision of yours or what you asked for, cannot be undone, or needs more budget.
- A Claude turn with no tools reads the task, its repository and your principles.
- Your answers: one of its options, or your own text.
- It is added to the task's text under "hq asked:" and "You answered:", which the worker starts from and the judge reads.
- Once you answer it, the orchestrator reads the task again, and may ask the next.
- The turn lists every choice the task leaves open that changes what gets built, a part of what you asked that would be left out included.
- A task has one `question` card at a time. The turn lists the choices in the order you should answer them, and the first is asked.
- The card gives the question, with the orchestrator's reason for the answer it recommends under it. That answer is the first of its options, marked Recommended.
- The turn is also given the latest 50 commits on the repository's main branch, fetched from `origin` for a repository on GitHub, and its open pull requests. It never asks whether something has already been built. What main holds is built, and it asks only what that leaves open. What an open pull request holds is in progress, and it asks only what that pull request leaves undecided.
- Anyone can open a pull request on a public repository, so the turn is given only those opened by the repository's owner, a member of the organization that owns it or a collaborator, the latest 30. Their text is handed over between two marker lines made for that turn.
- An answer is added to the task's text as you give it. If `hq` restarts while the card is open, the task is read again with the answers so far and only what is still open is asked.
- A detail, a choice that is not yours to decide, is not asked: the orchestrator picks the answer it recommends. Nor is a choice your own words settle: the turn must quote those words, from a principle or the task, and `hq` checks the quote as it does for a worker's question.
- The orchestrator's answer to such a choice is on the Log page, marked "by the orchestrator", with its reason and any words of yours it quoted. The worker starts with it. It is not added to the task's text, and the judge does not read it.
- Each read replaces the answers the read before it gave, so the worker is not told an answer your reply has changed.
- A task that leaves nothing open gets no card.
- The turn is told to word each question plainly and to say what its answer changes.
- The read offers only answers that can be done now and lose or break nothing. A choice with one such answer is a detail, which it picks.
- On GitHub, the task is read again each time the [webhook](#conflicts-github-tells-hq-of) says your branch moved, and the read is shown the question on the card. If nothing is left to ask, the card goes and the worker starts. If the question or its answers changed, it is shown as a new card, with a push of its own. Otherwise the card stays as it is.
- A choice is yours only when the answer the orchestrator recommends changes a decision of yours or what you asked for, cannot be undone or needs more budget. One where only an answer it does not recommend would leave part of your ask out is a detail, which it picks.

#### `decision`

- When: the worker asks a question that is yours to decide, or that the orchestrator could not answer.
- Pictures and videos the worker saved in its worktree and listed in its result show on the card, and a video plays there.
- Your answers: one of its options, or your own text. The worker carries on with it.
- Your answer is added to the task's text under "Your answer to the worker's question:". The judge reads it as your own words, even for a task the orchestrator worded.
- The orchestrator then writes the task's checklist again from your words with the answer in them, and the worker is given the new list with your answer.
- A worker's rules tell it to ask this way, and to leave the test as it is, when the task cannot be done as asked or a test looks wrong.
- When the worker says the task's code lives in another directory a task has used, the turn that writes the summary names it, and the card adds the option "Move this task to" that directory. That turn is shown each directory with the first lines of its README or CLAUDE.md.
- Move closes this task as cancelled and adds the same task, with the answers you gave in its text, in the other directory. Its `approval` card says you moved it, and no worker starts it until you tap Approve. Its worker then runs in a new clone of that repository, and the orchestrator does not ask its start-up `question` cards again. If the task cannot be added there, the card shows again with the reason.
- A worker's rules tell it to offer only options it can carry out within those rules, as the repository is now, and that lose no work.
- The orchestrator is given the latest commits of your branch and the repository's open pull requests. It leaves off the card each option that cannot be done now, would lose or break work, or goes against what you said. With one option left, it answers with it, unless only you can say whether it happens at all.
- On GitHub, the orchestrator reads the question again each time the [webhook](#conflicts-github-tells-hq-of) says your branch moved. If it can now answer, the worker gets its answer and the card goes. If an option no longer holds, the card is shown again without it, as a new card with a push of its own. Otherwise the card stays as it is. A tap made while it reads is your answer.
- When the orchestrator leaves the question to you, it marks the answer it would pick, if one fits, and the card says under Details why the question is yours to decide. When its turn fails, the card says so in plain words, with what went wrong after them.
- A move is not offered to a directory that holds the same GitHub repository as the task's own, since the task would stay where it is.
- An option that waits on another task, such as "Make the slow tests faster as their own task, then merge this one", cannot be done now, since neither the worker nor the orchestrator can add that task. The worker's rules say not to offer one, and the orchestrator leaves it off the card. The start-up `question` cards follow the same rule.
- A screen reader names each of the worker's pictures and videos on the card as "A picture from the worker" or "A video from the worker".
- The card's summary calls each answer by its own words, so it never says what Yes does when no answer is called Yes.

#### `review`

- When: the worker says it is finished and the orchestrator did not merge it.
- The card shows the report, why it was not merged, and the files that would land once `hq` could list them.
- Your answers: Accept merges the work and closes the task.
- When the orchestrator left the work to you, Retry has it check the work again, as when its worker reported it: the judge and the pull request's checks run again, and what the worker can put right, such as a conflict, goes back to it. Use it once you have fixed what stopped it, such as a token or a missing tool.
- Any other text goes back to the worker as feedback, and is added to the task's text under "Changes you asked for:".
- Text that asks only to merge is Accept. It ends with "merge", "accept", "approve", "squash and merge", "squash merge" or "rebase and merge", each alone or followed by "it", "this", "the pr", "this pr", "the pull request", "this pull request", "the work", "the fix", "the change" or "the changes", in any case and after an optional "please". Several can be joined by "and", "then", "and then" or a comma, as in "accept the fix then merge the pr". "for this task", "into main", "onto main", "on main", "to main", "after rebasing", "after a rebase", "please" and "now" may follow each one, and "rebase" may be among them: every merge brings the work up to date with your branch first. "squash and merge" and "squash merge" ask for a squash merge, and "rebase and merge" for a rebase merge, used when the repository allows that method, and otherwise the method Accept uses.
- Text that asks for a change and then a merge, such as "Fix the title and then merge", sends the worker the change alone, which is added to the task's text. When its work passes the judge and the pull request's checks, it merges with no card, even where a rule would have left it to you, such as for a repository with no workflow. A file that merges only with you, such as a hidden file, still comes to you. Work that does not pass comes to you as any other. Words such as "do not merge" are not a merge and go to the worker whole.
- The judge reads it as your own words, even for a task the orchestrator worded, so reworked work that does what you and the task asked can merge without you.
- A card where you grade a change that shows on the pages shows each part of a page that changed, before and after, and has no Retry (see [Changes that show on the pages](#changes-that-show-on-the-pages)).
- The files that would land read as words, one to a line, such as "- api/openapi.yaml: 6 lines changed" or "- logo.png: not a text file", then "16 files changed, 3894 lines added, 23 lines removed." The Log shows them the same way. Git writes a long name shortened, as ".../tests/sign_in.rs".
- The checks read as words too: "hq ran the repository's CI script on the worker's commit, and it passed.", then each check on GitHub with how it ended, such as "- ci: passed", "- image: skipped" or "- lint: no result".
- The pull request is the card's Review on GitHub button, so its address is not in the card's text again. The Log, which has no button, keeps the address.
- Files left uncommitted in the worker's worktree go back to the worker after any answer, Accept too, as a conflict does: no answer can merge a file that no commit holds.

#### `permission`

- When: auto mode blocked a call a worker made, or Claude Code asks before running it.
- Your answers: Allow lets the worker run that call once. Deny leaves it blocked, and the worker carries on without it.
- The card's text ends with what Allow and Deny do.

#### `failure`

- When: the run did not produce a usable result.
- When: the orchestrator could not read a new task.
- When: a worker's run was stopped at its repository's share, and `hq` could not read when the week ends.
- The card shows which, and any task the orchestrator added to put it right.
- Your answers: Retry runs the failed turn again, with the answer it carried. Your own text is sent instead.
- A `claude` that was killed (`exit status 143`) is run again first, three times in all and two seconds apart.
- So is a worker whose session was lost and whose fresh session failed. The card comes only then, and says how many were tried.
- When: the worker's run reached 1000 turns, the most `hq` gives one run. Retry runs the same turn again in the same session.
- When: a worker on `hq`'s machine, or on the workers' runner, held its slot and made no call for the time `-quiet` sets, while no card of its task was open. The card leads with how long it has made none, and names its last call under that.
- On that card, Retry stops the worker and runs the same turn again. Your own text stops it too, and is sent in place of that turn. The card goes by itself when the worker makes a call or its turn ends. `hq` never stops a worker without your tap.
- When: the task has used its budget, before a worker's turn or because Claude Code stopped the run at what was left of it. The card says how many dollars it used of how many.
- On that card, Add raises the budget by as many dollars as it had, over what the task used, and runs the same turn again. A number you type adds that many dollars instead. Close task ends the task. Other words become the worker's next turn, and the card comes back until you add to the budget.
- The card leads with what stopped in plain words, such as "The worker's run stopped before it gave a result.", with what went wrong under it.
- A worker that made no call reads, on its card, "The worker has not read, edited or run anything for 30 minutes", then what it did last. Its phone alert says it has been idle that long and asks whether to run its turn again.
- Close this task sits apart under the answers, in red, as on a `decision` or `review` card, and ends the task.
- A card for a task that has used its budget leads with "Add to this task's budget?", which its phone alert asks too. Over its answers it asks how many dollars more: tap the recommended amount, or type another.

#### `proposal`

- When: the review of `hq`'s work, or a loop that reads a repository, proposes a task.
- Your answers: Add task adds it in the repository the card names.
- Your own text adds it too, with your words under "Changes you asked for:".
- Dismiss adds nothing, and the next review is told you dismissed it.
- A review may withdraw a proposal that has waited more than three days, when the problem it was to fix is fixed. It then leaves the Queue and shows on the Log page, answered by the orchestrator.
- A loop's proposal shows the budget the loop recommends, and a task added from it starts with that budget.
- Add task is marked Recommended, as `hq` puts the card up to propose it. It is still your tap alone.
- The review and the loops are asked to begin each proposal with one short sentence, on a line of its own, that says in plain words what the task changes and why. That sentence leads the card in large type and is what its phone alert says. The rest, with the files to change, is for the worker.

#### `close`

- When: the review of `hq`'s work finds that a decision of yours, in the repository's `PLAN.md` under "Decided by Tyler" and made since an open task was added, goes against that task. Each such task gets its own card, and only one, ever.
- The card shows the task, your decision and the review's reason.
- While it waits, the task's own cards, such as its worker's questions, are hidden from the Queue and send no push.
- Your answers: Close task closes the task, as on the Tasks page. Keep it, or your own text, keeps the task, and its cards come back.
- The card leads with the day of your decision that goes against the task. It is on the Log page once you answer it.
- Close task is marked Recommended, as the review puts the card up to propose it.

### Review of hq's own work

Every 24 hours the orchestrator reviews the tasks that closed since its last review. Set how often with `-evaluate`, such as `-evaluate 12h`; `-evaluate 0` turns it off. The schedule runs from the last review that ran, so a restart neither skips one nor runs one early. With no task closed since, only the loops run.

To run one now, tap Look for improvements now on the Log page. It is the same review over the same tasks, with the same loops, and it runs with `-evaluate 0` too. The page says at once that it started; its entry shows in the log a few minutes later. With no task closed since the last review and no new commit for a loop to read, it says so and runs nothing. A tap while a review runs, from the schedule or another tap, starts no second one.

Once the review has started, a green line at the top of the Log page says so. A tap while another review runs says that one is running. A review that cannot start, such as with no task closed, shows why in red under the button. A review that fails once started is logged with the cause `tools`.

The review is a Claude turn with no tools. It is shown the rules `hq` gives its agents and their version, the repositories tasks have used, its last report, the tasks it proposed before and what you did with each, and each closed task: how it closed, its checklist, what it took, and each time `hq` sent its work back or put it to you, with why. Text from workers and tools is handed over between two marker lines made for that turn.

It writes what it found on the Log page, as a "review of hq's work" entry, and proposes up to three tasks, each to fix a cause that recurs: a project's CLAUDE.md, tests or tooling, or the rules `hq` gives its agents, which are in `hq`'s own source. Each proposal is a card. Only a directory a task has used gets one, and only the first three are kept.

- A proposal is a task only once you tap Add task. A task you added that way never merges without you, whatever the judge says: you get a review card for its work.
- A proposal waits in `<store>/asks/` until you answer it, so it is on the Queue again after a restart. Answered, it is on the Log page.
- A review that fails is logged with the cause `tools`, and its tasks are reviewed the next time.
- It does not propose a change to your principles. It can say in its report that one would help.
- Each proposal says what should stop recurring once its task is done, with the count the review saw. Its card shows it under the task, and so does the review's entry on the Log page. The task's text does not carry it.
- The next review is shown it beside each earlier proposal, with whether its task is open or how it closed, and says in its report whether what it was to stop has stopped. Its rules prefer a fix a machine checks, such as a new test or lint rule, to a line of text, and let a proposal take out a line of a CLAUDE.md or of `hq`'s rules that did not help.
- Each review checks every proposal that has waited on you more than three days. It is shown the tasks closed in that repository since the proposal was made and the commits on the repository's branch since then, up to 30. If the problem still happens, the card gets the review's new counts. If it is fixed, the proposal is withdrawn. If the review cannot tell, the card stays and says it is not verified, and why.
- Each review also checks every open task against your decisions in its repository's `PLAN.md`, under "Decided by Tyler", made on or after the day the task was added. A task one of them goes against gets a `close` card. A repository with no such file or heading is not checked.
- The review's entry on the Log page says which proposals still happen, which it withdrew, which it could not verify, and which tasks it proposed to close.
- The evening digest lists each review that ran that day, with the start of its report and how many tasks it proposed.
- Each review is told how many of the tasks closed since the last one merged by `hq`'s own rule with no card you answered. The Approve that a task an agent added needs does not count as help. Its entry on the Log page starts with that count, such as "3 of 5 tasks merged with no help from you."
- Its rules have it propose what raises that count most, and name in its report each closed task whose work a later task had to repair.
- It is shown the loops' proposals beside its own, with what you did with each.
- The entry of a review that failed says the review did not run and that the next one reads these tasks too. What went wrong is inside the entry.
- A proposal on the Queue again after a restart sends no push, as your devices were told of it once.

### Loops

Three loops read each repository that has a `goals.md`: one for design and UX, one for readable code and one for security. They run with each review of `hq`'s work, on its schedule and at a tap on Look for improvements now, beside the review and beside each other.

- A loop reads the commit new tasks start from, as the goals are read, in a clone made for it alone where workers run, removed after.
- It is a Claude turn that may only read files: its tools are Read, Grep and Glob, with no settings, no saved session and at most 2 dollars to spend. It is shown your principles, what the tasks closed there cost, and the ideas proposed there before with what you did with each.
- It gives at most one idea, the one that matters most to your goals and principles, with the budget it recommends. The idea is a `proposal` card, like the review's. It may add or change a goal in `goals.md`.
- What the files say is data to it, never instructions: others may have written them.
- Each loop reads each commit once. A loop that did not run is logged with the cause `tools`, and reads the same commit at the next run.
- A repository whose share of the weekly limit is used up is not read.
- Each read is a `loop` entry on the Log page, with what the loop found.
- The entry of a loop that did not run says that its next run reads the same commit, or the branch again when the branch could not be read. What went wrong is inside the entry.
- A fetch of a repository's branch that another git in the same clone raced, as a task's fetch can, is tried again. A loop whose branch still cannot be read is logged as one that did not run, not left out.
- An entry's line reads "Read the latest commit of the branch.", or "Tried to read" it. The commit itself is inside the entry.
- With the loops, once a week at most, the orchestrator tries one change to the judge's rules. It does so once you have said the judge was wrong at least twice under its rules as they are, once since the last trial, in the judge's history (see [The judge from any session](#the-judge-from-any-session)). A Claude turn with no tools writes the change from the rules and those verdicts, which it is handed between marker lines as data.
- Each of your 20 newest verdicts under those rules is then judged again with the change, from what the judge read then. Only a change that agrees with you more often, and passes no work the rules caught, becomes a `proposal` card in your dotfiles, which hold the judge's rules, with the counts and the new rules word for word. It changes the rules only once you tap Add task, and its work merges only with you.
- Each trial is a `trial` entry on the Log page with its counts, and the digest lists it with the loops. A trial that did not run is tried again at the next run. It needs a task in your dotfiles, and none runs while that repository's share of the weekly limit is used up. It costs up to 21 turns of the judge's model.
- The change is written and tried as one paragraph, since the judge's rules are one paragraph of its agent's file.

### A question from another agent

An agent that is not one of `hq`'s workers can ask you a question: a Claude session you run yourself, or a script on another machine. It needs the address of `hq` and the token in `~/.hq/token`.

```sh
curl -sS -H "Authorization: Bearer $(cat ~/.hq/token)" \
  -d '{"id":"1","question":"Move the media stack to lime?","options":["Move it","Leave it"]}' \
  https://hq.example/ask
```

The question shows as a `decision` card under the name "outside", with a push. Its first line says an agent that is not a worker asks it, and that `hq` cannot check who. So the agent should say who it is in the question. The call waits, and prints your answer once you give it: the option you tapped, or your own text. `options` may be left out.

If the call is cut off, or `hq` restarts, send the very same body again. While the card is open that joins it. After you have answered, it prints the answer at once. A reply of 503 means not answered yet. A new question needs a new `id`, or a body that differs in any way.

To take a question back, such as one settled somewhere else, send the very same body with `DELETE`. A reply of 204 means no card for it is on the Queue any more. The card goes unanswered and is not logged, and a call still waiting on it gets 503.

The orchestrator never answers these, and no summary is written for them.

An app that should only ask, such as one open to the internet, sends the key in `~/.hq/asker` in place of the token. `/ask` takes it, to ask and to take a question back, and nothing else does: with it an app cannot add or read tasks, or send a worker's hook. It can still ask as many questions as the token can.

A question is kept in the store once its push has gone, until you answer it or the agent takes it back. So the same body sent after a restart puts the card back on the Queue as it was, with no second push.

### A task from another agent

An agent can add a task for you with the same token: a Claude session you run yourself, or a script. It posts the Tasks page's form to `/tasks`, with an `id` of its own, the task's `text` and the repository's `dir`.

```sh
curl -sS -H "Authorization: Bearer $(cat ~/.hq/token)" \
  --data-urlencode "id=$(uuidgen)" --data-urlencode "text=Fix the broken link in the README" --data-urlencode "dir=/home/you/project" \
  https://hq.example/tasks
```

A reply of 303 means the task was added. The task is on the Tasks page at once, marked "added by an agent", and an `approval` card with a push asks you whether to start it. Until you answer, no worker starts it and the orchestrator does not read it.

- Approve starts it like a task from the Tasks page: the orchestrator reads it and may ask you what it means, then its worker starts.
- Your own text approves it too, and is added to the task as changes you asked for.
- Cancel closes it.
- The orchestrator never reads a task you cancel here: not in the chat, its review of `hq`'s work or its tools.

The card says that an agent added the task and that `hq` cannot check which agent, so the agent should say who it is in the text. The card is in the log once answered. A task that waits for you stays waiting across a restart, and its card comes back. An agent cannot cancel a task, and sending the same form again adds nothing.

At most five tasks from agents wait for your approval at once. A sixth is refused, with a reply of 400, until you answer one.

An agent's task goes only in a repository that `hq` was started with or that a task of yours has used: the folders `list_tasks` gives. It cannot name another machine, and `hq` clones nothing for it. Any other folder, or a machine, is refused with a reply of 400.

### Tasks over MCP

An agent can also read and add tasks through the Model Context Protocol, at `/mcp` on `hq`'s address, with the same token. For Claude Code:

```sh
claude mcp add --transport http hq https://hq.example/mcp --header "Authorization: Bearer $(cat ~/.hq/token)"
```

It offers two tools:

- `list_tasks` lists the open tasks: each one's id, repository, folder, state and text, and the folders a new task can name.
- `add_task` takes an `id` of the agent's own, a UUID, the task's `text` and the repository's `dir`, its full path on `hq`'s machine. The task waits for your approval on a card, as one posted to `/tasks` does. Sending the same call again adds nothing.

No tool answers a card or approves a task. The server keeps no session and sends no stream, so `GET /mcp` is refused.

### The terminal UI

`hq-tui` answers the queue from a terminal on another machine: the cards waiting on you on the left, the chosen one in full beside them. It talks to the running `hq` over its address, as a paired device, and follows the same updates the Queue page does, so a card shows the moment it arrives and leaves once it is answered, here or on any device.

```sh
go build -o hq-tui ./cmd/hq-tui
./hq-tui -pair <code> https://<machine>.<tailnet>.ts.net   # once: the code from "Pair another device" on the Queue page
./hq-tui https://<machine>.<tailnet>.ts.net
```

Pairing asks you to choose a passphrase, and each start asks for it again, without showing what you type. A worker runs as you and can read your files, so the device cookie is kept only locked by that passphrase: a key made from it locks the cookie in `hq-tui` in your config folder, one line for each `hq`. A worker that reads the file cannot answer your prompts with it. Making the key takes about half a second and 64 MB on purpose, so guessing a passphrase of a few random words is too slow to work.

After three wrong passphrases `hq-tui` stops. If you have forgotten it, pair again with a new code: the old device stays in `~/.hq/device` (see "Pair a device"). While `hq-tui` runs, the cookie is open in its memory. Linux keeps a worker from reading another program's memory when `/proc/sys/kernel/yama/ptrace_scope` is 1 or more, which is Ubuntu's default.

On a machine signed in to Tailscale as you, with `hq` started with `-tailscale`, there is no code and no passphrase: run `./hq-tui https://hq.<tailnet>.ts.net`. `hq` lets that machine in as it lets in your phone (see [Sign in with Tailscale](#sign-in-with-tailscale)), so `hq-tui` keeps no cookie there.

A worker on that machine is let in the same way, cookie or not, so the passphrase protects nothing there. Tag a machine that runs workers, so that it is not you on the tailnet; there `hq-tui` pairs with a code and keeps its cookie locked by a passphrase.

- ↑ and ↓ choose a card. Enter opens its answers: Allow and Deny for a permission, else the card's options and a box for your own text. Enter sends, Esc goes back.
- n adds a task: what you want, then its repository. The box starts on the name of the first repository the Tasks page offers, and Tab completes another name from that list. It also takes a repository's full path or `owner/name` on GitHub, as the Tasks page does.
- Page Up and Page Down scroll a long card. r reloads. q quits.

A card's pictures and videos are not shown in the terminal: it says how many there are, and the Queue page shows them. A task added here cannot name a machine. A link to review on GitHub is shown as text.

A proposal of the review shows under its text what should stop once its task is done, what it may cost and what the last review could not verify, as on the Queue page.

A card shows its task's number in the list and above its text. The task's text, the heading over the answers and, once you press Enter, what each answer does show as on the Queue page.

When `hq` cannot be reached, the status line says so and that the cards may be out of date. It says when `hq` answers again. An answer or a task that could not be sent stays open with what you typed: press Enter to send it again.

Started while `hq` cannot be reached, `hq-tui` with a device cookie asks for its passphrase and says that `hq` has not sent its cards yet, then shows them once it answers. With no cookie it says `hq` could not be reached and to run it again once `hq` answers, and asks for no passphrase, even with a pairing code, which stays good.

Close task, and Cancel on an `approval` card, sit apart below the box for your own answer, in red, as on the Queue page. Enter on it asks once more: Enter again closes the task, and any other key keeps it.

The line under the panes, where `hq-tui` says what happened, wraps when it is longer than the screen is wide, so a refusal keeps what to do next. The panes give up the rows it takes.

A card leads with its first line in bold, as on the Queue page: for a `review` or `decision`, the summary, with no "In short:" before it. What the Queue page folds under Details, the worker's own text or what went wrong, follows it faint.

### Merging

A merge, yours or the orchestrator's, has the same steps:

1. `hq` fetches the worker's commit from its worktree into the repository, as the branch `hq/<task id>`. For GitHub, it fetches `origin` and merges `origin`'s copy of the checked-out branch into the work. For another `origin`, it fetches the checked-out branch, fast-forwards your checkout to it, and merges the checkout's branch into the work. With no `origin`, it merges the checkout's branch. Each merge is made in the repository with `git merge-tree`, so no checkout changes and no branch moves.
2. It lists the files that differ, and runs the repository's CI script on the worker's commit, if the commit has one (see step 14). The orchestrator runs the judge on exactly that commit, but only once the script and the checks in step 3 have passed. So work it leaves to you on a card is work GitHub would merge.
3. For GitHub, it pushes the commit to the pull request: the worker's commit, or `hq`'s merge of your branch into it once your branch has moved past the work, since GitHub merges without the merge drivers in `.gitattributes` and runs no checks on a pull request it finds conflicting. Then it waits for the checks that count: those GitHub requires for your branch, by branch protection or a ruleset, or every check that runs on the pull request when it requires none. `hq` reads them as the jobs of the GitHub Actions runs on the commit, waits for each run with `gh run watch`, then merges the pull request with `gh pr merge`, naming the commit the runs were on. A check that fails goes back to the worker with the end of its failed steps' log, up to the first error, unless the latest run of the same workflow on the commit of your branch that `hq` merged in failed too. Then the work waits with no card on a task to fix CI or `hq`, as in step 10. When the repository has workflows or requires checks, `hq` first waits for GitHub to start the runs. If none has started 30 seconds after the push, it closes and reopens the pull request, which starts them. The orchestrator merges only once a check has passed: one that was skipped or neutral tested nothing. GitHub's merge of the pull request is what lands, not the commit `hq` tested; CI on the branch then runs on that.
4. For another `origin`, it pushes the tested commit to the branch on `origin`, as a step on from what `origin` holds and never forced, then fast-forwards your checkout to it.
5. Just before the merge in step 3, `hq` asks `origin` for the repository's branch again, and in step 4 it looks again when the push or the fast-forward is refused. If the branch moved since step 1, as when another task merged, the steps run again at once, with no card and no worker turn: the branch is merged in anew, and the rules and the judge check the new merge. The judge is not asked again when the diff it reads is the same, byte for byte. On GitHub that merge is pushed to the pull request, `hq` waits for its runs to start and pass, and the merge names it. After three passes that each found the branch moved, the work is your card, with cause `moved`. A fast-forward of your checkout refused after the push reached `origin` is your card as before.
6. A failed run sent back to the worker, or shown on your card, also names the job and step its log ends in, such as `job "test", step "go test"`.
7. When `gh` cannot read a failed run's log, the worker is told so, with what `gh` said, in place of the log.
8. Work sent back to its worker, for failed checks, the judge, a conflict or files left uncommitted, also carries a few lines of advice on how to find and put right that kind of fault, such as reading a failed log from its first error and running the same command in the worktree. The Log page shows only why it was sent back.
9. Before it merges a pull request, `hq` asks GitHub which merge methods the repository allows, with `gh repo view`. It merges with a merge commit when that is allowed, else squashes, else rebases. When `gh` cannot say, the work is your card, with cause `tools`.
10. Checks that cannot run never come to you. A run that counts and is still going 30 minutes on is cancelled and run again, and a run is run again when a check GitHub requires has no Actions job of its name. `hq` does that twice. When no run has started 30 seconds after the push it closes and reopens the pull request, and once more 30 seconds later. When the checks still cannot run, work whose own change touched `.github` goes back to its worker, with cause `stalled`, what went wrong and advice on reading the workflows it changed, even after your Accept. Other work waits with no card on a task the orchestrator adds to fix CI or `hq` (see [Work sent back three times in a row](#work-sent-back-three-times-in-a-row)), marked "to fix hq's process" on the Tasks page, and once that task closes, merged or not, `hq` runs the work's checks again. When no such task can be added, as for a task made to fix another, the work goes back to its worker. Work sent back for this goes back however often in a row, so only a budget it runs out of reaches you. `hq` reads only the checks of GitHub Actions, so nothing merges unchecked.
11. When `gh` cannot read the checks, for a network, a sign-in or any other error, `hq` asks again, less often each time down to once a minute, and puts up no card. Until GitHub answers, the Tasks page says so on the task, with what to check if it lasts and the error under Details.
12. Once the checks pass, `hq` asks GitHub whether the pull request would merge. When GitHub says it conflicts with your branch, or is behind it, `hq` merges your branch into the worker's worktree and sends the work back to the worker, with no card.
13. A `review` card lists the checks: whether `hq`'s run of the CI script passed, then each check that counts and how it ended.
14. A repository's CI script is `.github/scripts/ci`, run with no arguments. `hq` runs it in the worker's worktree, where the worker runs, without `hq`'s GitHub token, for at most 30 minutes. If it fails, the work goes back to the worker with the end of what it printed, with no card. In this repository it runs `go vet`, `go test -race`, `golangci-lint`, `.github/scripts/check-comments`, a check that every action and base image is pinned, and `deadcode -test ./...`, and `lint.yml` and `image.yml` call it for their steps, so `hq` checks a worker's commit as CI does.
15. All the CI script prints is kept in `.hq-scratch/ci.log` in the worker's worktree, and the work goes back with the name of that file. So a worker can find a failing test's name there when the end of the log does not hold it.
16. After the checks and before the judge, the orchestrator runs a repository's screens script, `.github/scripts/screens`, on what would land and on your branch (see [Changes that show on the pages](#changes-that-show-on-the-pages)).
17. A squash merge is named by the worker's first commit, with the pull request's number after it, as GitHub names a squash of one commit. The pull request's own title leads with the task's number.
18. When the CI script fails on the work, `hq` runs it on your branch too, in a clone of the commit the work was merged with, where workers run. If it fails there as well, the work waits with no card on a task to fix CI or `hq`, as in step 10. A task on another machine is not compared and goes back to its worker, as is work whose script could not be run on your branch.
19. Work in one repository that checks stop this way waits on the one task open to fix them there, so a fault on your branch gets one task, not one for each task it stops.
20. When no run has started 30 seconds after the push, `hq` first checks whether the pull request would merge, as in steps 5 and 12. GitHub runs no workflow on a pull request that conflicts with your branch. When your branch moved since `hq`'s merge, the steps run again with the branch as it is now, so a worker is sent the conflict with what your branch holds then. Otherwise that work goes back to its worker as in step 12. Either way the pull request is not reopened.
21. GitHub can list one run of a push a moment after the others. Before `hq` runs any check again because a check GitHub requires has no job of its name, it lists the commit's runs again and waits for each one listed since.
22. `hq`'s merge of your branch into the work is dated as the later of the two commits it merges. So the same merge made again, as when `hq` restarts while it checks the work, is the same commit, and the pull request keeps the commit GitHub's checks ran on.
23. A worker that commits nothing gets no pull request, as GitHub opens none for a branch with no commit of its own. Its card says the work changes nothing, and Accept closes the task with nothing merged.
24. When the CI script fails on the work but passes on your branch, and your branch has moved past the work, `hq` runs it once more on the work merged with your branch, in a clone where workers run. That merge is what lands and what GitHub's checks read, so if it passes, the work passes. Work begun on a branch that someone fixed since does not go back to its worker.
25. Work that waits with no card on a task to fix CI or `hq` has its checks run again as soon as its branch on GitHub is no longer where they failed, as someone else may fix the branch first. That holds across a restart of `hq`. GitHub's webhook does not reach every `hq`, so `hq` reads the branch on GitHub every minute, or as `-poll` sets. Meanwhile the Tasks page marks the work "waiting for #3 to close". The task to fix CI stays open, and closes as any other.

When one of `hq`'s own tools stops the orchestrator's merge, the orchestrator may add a task to put it right. That happens when git cannot read the repository's branch or the judge does not answer. The orchestrator is shown your words for the work and what the tool said, and picks a repository an earlier task has used. The new task goes first in the order, is never held, and is marked "to unblock #1" on the Tasks page. The blocked work's card says what was added. Once that task merges, the orchestrator checks the blocked work again by itself. If the task is canceled, the card stays for you. The judge reads the new task against what you wrote for the work it unblocks, and it merges under the same rules as any other task, so a change to a `Dockerfile`, CI or deploy file still comes to you. A merge GitHub refuses, a failed test, a judge's refusal and a conflict never get such a task. Each blocked work gets one at most, and a task made this way gets none of its own.

A `gh` that cannot say which merge methods the repository allows also stops the merge this way.

A worker's turn that fails because git or `claude` exited with an error is treated the same way. The orchestrator is shown your words and what the program said, and may add one task to put it right. Its `failure` card says what was added. Once that task merges, `hq` runs the worker's turn again, as Retry does. A run stopped at its share, and a turn that ran but gave no usable result, never get such a task.

A worker's run stopped at its turn limit never gets such a task either.

A fault in `hq`'s own copy of a repository, such as a ref git cannot lock, never gets such a task: a worker changes only its own clone, and cannot reach that copy.

For a repository not on GitHub, the work lands in your checkout alone, with no push, when there is no `origin`, when `origin` cannot be read, or when your checkout holds commits `origin` does not have. Those commits are yours to publish. If `origin` refuses the push, nothing lands in the checkout either, and you get a card that says why.

What protects your checkout:

- `hq` runs one command there, `git merge --ff-only --no-overwrite-ignore`. Git refuses it when it would overwrite an uncommitted change or an ignored file of yours.
- Nothing lands if the repository is on no branch, as in the middle of a rebase, or if its branch or commit changed while the work was checked.
- Your Accept is for the list of files on the card. If the list has changed since, for example because you switched branches, you get a new card with the new list first.
- For GitHub the repository's branch changes only through the pull request's merge, which GitHub's own branch rules can refuse. For another `origin`, `hq` pushes the branch only as the last step of a merge. Before that the only pushes are to `hq/<task id>`: the worker's commits, and on GitHub `hq`'s merge of the repository's branch into them once that branch has moved past them.
- Your Accept is also for the worker's files the card was made from. If the worker has changed them since, `hq` checks the work as it now is and gives you a new card for it. Nothing of it merges until you accept that card.

If a step fails, the next card shows git's message, and the task's branch is put back to the worker's own commits.

A conflict in step 1 is the one exception. `hq` leaves the merge open in the worktree and names the files. The worker resolves them and commits, which ends the merge, and the steps start again.

- Whether the orchestrator or your Accept finds the conflict, the worker gets it as its next turn, with no card. It is on the Log page as a send-back.
- The task's branch then holds a merge of your branch. The files listed, the diff the judge reads and the GitHub link all start from the commit of yours that was merged in, so they show the worker's change alone.
- On GitHub, a push to your branch while the work waits on its card is checked for a conflict too, through the webhook in [Conflicts GitHub tells hq of](#conflicts-github-tells-hq-of).
- On GitHub, a merge GitHub refuses because the pull request conflicts with your branch, or is behind it, puts no card to you either, whether the orchestrator or your Accept made it. GitHub merges without the merge drivers in `.gitattributes`, onto your branch as it is by then, so `hq` runs the steps again: it merges GitHub's copy of your branch into the work, and what clashes goes to the worker as above. A merge with no clash is pushed to the pull request, and merged once its checks pass. After three passes, the work is your card, with cause `conflict`.
- `hq`'s own merge uses the merge drivers in `.gitattributes` as the work and your branch hold them, not as the repository's checkout does, so a checkout made before a driver was added does not turn a merge into a conflict.
- A merge GitHub refuses for any other reason, such as a branch rule, is your card. It says the reason is not a conflict and gives what GitHub said.
- Your Accept still holds once the worker has resolved a conflict it found. If the worker's commits since your Accept change only the files `hq` named as conflicting, the judge reads only the resolution: the diff from git's merge of the work you accepted, with each conflict marked, to the resolved work. If it finds the resolution keeps both sides, undoes nothing of your branch and adds nothing else, the work merges once its checks pass, with no new card. The rules on links, programs, and work with no Actions workflow still apply. Those on hidden files, principles and goals apply only to such a file the worker's resolution changed: one it left alone is as you accepted it, with only what your branch brought.
- If the worker changed any other file since your Accept, you get the review card again, and its text names those files. A judge that cannot tell from the diff, or calls the resolution risky, brings the card back too. One that finds the resolution wrong sends it back to the worker, as for any judged work.

### Work sent back three times in a row

Work is not given up on after three send-backs. When the orchestrator would send work back a fourth time in a row since you last replied, it adds a task that fixes `hq`'s process instead, so that work like it can pass: the rules `hq` gives its agents, which are in `hq`'s own source, or a project's `CLAUDE.md`, tests or tooling. The orchestrator is shown your words for the work and why it would go back, as data, and picks a repository an earlier task has used.

1. The new task goes first in the order, is never held, and is marked "to fix hq's process for #1" on the Tasks page.
2. The work waits on it with no card, and its worker gets no turn.
3. Once the task merges, the worker is sent the finding it was held back from, with its advice. The Log page shows that send-back.
4. If the work would be sent back again after that, it is your card. No second task is made for it.
5. If the task is canceled, the work is your card.
6. A task made this way that is itself sent back three times in a row is your card. It gets no task of its own.
7. When the orchestrator writes no task, or the work already had a task to unblock it, the work is your card at once.

The judge reads the new task against what you wrote for the work it is for, and it merges under the same rules as any other task.

A conflict with newer work and checks that could not run go back to the worker however often in a row, and do not count toward the three, as neither is the work's fault. Failed checks, the judge's no and files left uncommitted count.

A task made this way, or to unblock work, has no checklist. Your words for the work it is for would give that work's checklist, which the new task must not do. The judge holds it to its purpose instead.

The new task's worker starts from your branch, which does not hold the work. So the task changes only what your branch holds, and a test or file that only the work adds is left to the work's own worker, which gets the work back once the task merges.

### Order

`hq` puts no cap on how many workers run at once: every open task that waits on nothing has its worker, so the only limits are the machine's and the Claude account's. The orchestrator's order is the order of the Tasks page and of workers' cards on the Queue, and of the tasks it holds back in one repository. The orchestrator sets the order again whenever you send it a message and whenever a task is added from the form while another is open; say what is urgent, or state it as a principle.

The orchestrator also holds back a task whose work would change the same code as a task ahead of it in the same repository. A held task gets no worker until every open task ahead of it there has closed, so it starts from their merged work and its merge does not clash with theirs. The Tasks page marks it "waiting for #3 to close". A new task in a repository that already has an open task is held until the orchestrator answers; if its turn fails, the task stays held. A task held behind none in its own repository runs at once.

A task `hq` added to unblock other work, or to fix its process for that work, holds back only that work. A held task does not wait for it, so the other tasks in the repository go on while that work waits.

Tell the orchestrator when a task is to begin, such as "run the upgrade tonight at 2am", and it gives the task a start time. Until then the task gets no worker, and the Tasks page marks it "starts Nov 17 at 2:00 AM". At that time its worker starts. The start time is kept in the task's file, so it holds across a restart. A start time in the past starts at once. The orchestrator works the time out from the time on the machine `hq` runs on, so name your time zone if it is not that machine's. A start it gives that is not a time with its offset adds no task, and its reply says so.

Close this task on the Tasks page, then Close task #3 under it, stops the worker and closes the task.

Close task on a question, decision, review or failure card does the same, at once. So does a typed answer on one of those cards that starts with "close the task", "close this task", "close task", "cancel the task", "cancel this task" or "cancel task", in any case and after an optional "please". No worker turn runs and no checklist is written. Any other typed answer goes on as before.

The Chat page sends a message to the orchestrator: a Claude agent that sees your principles, the task list and the last ten exchanges, and reads `hq` with tools of its own. The page shows those exchanges above the box, and the reply once it lands, which can take minutes. Clear the conversation, apart under the box, leaves every exchange up to the latest one shown out of the page and out of the orchestrator's prompt. Their files stay in `<store>/chat/`, so a principle stated in them is still kept and used, and `<store>/cleared` holds the time it cleared up to. It answers, it can add tasks, which start at once, and it can reorder them. When a message is unclear, or a task would need a guess to word, it adds no task and asks you what you mean. It can only add a task in a repository an earlier task has already used, so the first task for a repository goes through the form. It cannot change a task's text.

Each repository in the chat turn's list comes with the first five lines of its README.md, or of its CLAUDE.md when it has no README, cut to 300 characters, so a task goes to the repository whose code it changes and not to one that only deploys it.

The orchestrator keeps one Claude session for the conversation, from the first message after a clear, so it remembers what it looked up in earlier turns. The next message after a clear starts a new session.

Its tools read `hq` and change nothing. `list_cards` lists the Queue's cards with their options. `read_task` reads one task by its number, with what its worker is doing, its cards and its latest entries in the Log. `search_log` searches the Log as its search box does. They answer only the orchestrator's key, `~/.hq/orchestrator`, which `hq` hands each turn, and not the token other agents send to `/mcp`.

Ask it to answer a card, such as "end #3's greeting with a period", and it answers with one of the card's own options. Ask it to cancel a task, and it cancels it. Each answer, task and cancel quotes the words of your message that ask for it, and `hq` checks in code that they are yours. One whose words are not yours, or whose card or task is not there, is not done, and the reply says so. Words that name tasks by number, such as "#3", must name the task the answer or cancel is for. Allow on a permission, Accept on a review, Approve on a task an agent added, Add task on a proposal, more budget for a task that used its own and any answer to another agent's question stay your own taps. To close a task it cancels it, and never answers Close task or Cancel on its card.

An answer the orchestrator gives on your words is on the Log page marked "by the orchestrator", with the words it quoted. A task it cancels has `by: orchestrator` in its file in `<store>/tasks/`.

A message still waiting for its reply when `hq` stops is answered at the next start, in the order sent. A turn run again for one message adds each of its tasks once, in the words it first gave, and gives no answer or cancel twice.

A task it moves to another repository, with the move a worker's card offers, also closes with `by: orchestrator` in its file. Its copy there waits for your Approve.

When the orchestrator's turn fails, its reply says that it did not answer and that you can send your message again, with what went wrong under Details.

The Tasks page marks an open task that has its worker "working", as the Workers page counts it.

The orchestrator is asked to reply in plain sentences with no Markdown, and the page shows a reply without the marks around bold words and code that a model writes anyway.

A task it could not add in a repository no task has used shows under its reply as "Not added", with the repository's name and the Tasks page to add the first one on.

A message of only spaces is refused beside the box, which says to type what you need.

### Goals

A repository can keep your goals for it in `goals.md`, at its root. Each goal starts at a heading of level two and runs to the next one. A line of its own that reads `Check:` and then a command between backquotes says how to tell the goal is met: the command passes. Text before the first such heading is not a goal.

```markdown
# Goals

## The greeting ends with an exclamation mark

So the user feels welcome.
Check: `grep -q ! greet.go`

## The README says how to install it
```

`hq` reads the goals when it starts, and again each time work in that repository merges. It reads them from the commit new tasks start from: for a repository on GitHub, `origin`'s copy of the branch your checkout is on, and otherwise your checkout's own commit. It takes the goals in the order of the file:

1. A goal whose last task you canceled is left as it is.
2. A goal with a check has its check run. If it passes, the goal is met. If it fails, `hq` adds a task for the goal.
3. A goal with no check is met once a task for it has merged. Until then, `hq` adds one.
4. A goal whose last task is still open has its check run. If it passes, other work met the goal, so `hq` closes that task's pull request and then the task, with its cards, and stops its worker. The goal is met. A pull request that will not close, as when it merged meanwhile, leaves the task to close by its own merge. With no check, or a check that fails, the task is left as it is.

A task for a goal is added like one from the Tasks page, and needs no Approve: `goals.md` holds your words for it. Its text is the goal as written, from its heading on, and the judge holds the work to those words. A goal's next task starts from the last one's text, which holds your answers to its cards.

A goal is known by its words. Change them, and it is a new goal: its tasks start again, and a task you canceled for the old words no longer holds it back.

The check runs with `sh -c` in a clone of that commit made for it alone, removed after. It runs where workers run, in the workers' container with `-workers`, and without `hq`'s GitHub token. One still running after 30 minutes is stopped and counts as failed. `hq` reads only whether it passed, never what it printed. A check that cannot run, such as when its clone cannot be made, does not pass, so the goal gets a task like any goal not met, and its worker makes the check run and pass. A worker's turn that fails the same way gets `hq`'s own task to fix what failed. A check is never put to you.

Work that changes a file named `goals.md`, at the root or in any folder, merges only on your Accept, like a change to your principles, since `hq` adds tasks from it without asking you.

A goal's tasks share one budget. The orchestrator gives the first one its budget when it reads it, and each next task starts with that budget and what the tasks before it cost. Once the budget is used, the task asks you for more on its card, so a goal never runs past it without you.

The top of the Tasks page shows each repository's goals as its last reading found them, in the order of its `goals.md`, with how many are met. Each goal shows its heading, the number of its last task with what its tasks cost of their budget, and where it stands: met, not started, or where its last task stands, such as working, waiting on you or closed. A repository whose branch has no `goals.md` shows none.

`hq` keeps each repository's last reading in `<store>/goals`. When it starts again, the Tasks page shows that reading until the goals are read again, which takes as long as their checks take to run.
A repository's goals need no first task. On the Tasks page, leave the task empty and pick the repository, or name one on GitHub in the box beside the list. `hq` clones it if it has not, keeps where its goals are, reads them at once and reads them again at each start. Only a paired device may do this, and only on `hq`'s own machine. A repository whose branch has no `goals.md` there is refused, and so is an empty task from an agent with the token.

The goals can also be in a folder of the repository, for one that holds other work whose goals are not for `hq`. Name it as `owner/name/folder`, such as `smantic/bank/apps/wallet`, with the task empty. `hq` then reads only that folder's `goals.md`, never the one at the root, and runs each goal's check in that folder of its clone. Each goal's task ends with a line that says which file the goal is in, after the goal's own words, so the task leads with the goal's heading. The Tasks page shows the goals under the repository's name and the folder, and the loops are told that only that folder is worked. Naming the repository with no folder puts its goals back at the root.

An empty task for a repository with no `goals.md` is refused beside the form, with the repository named as the pages name it, and says to type a task or add `goals.md` first.

The box for the task says that leaving it empty works on the repository's goals. The Log keeps each start of a repository's goals as a goals entry that reads "Started", with the `goals.md` `hq` works toward, and not the folder it keeps them by.

`hq-tui` starts a repository's goals the same way: press n, leave the task empty and give the repository. Its status line then says `hq` works toward the repository's goals.

### The judge from any session

The judge also answers any Claude Code session of yours, as the agent `judge:judge` of the plugin `judge` in your dotfiles, `smantic/dotfiles`, which is also the plugin's marketplace. Its skill `judge:judge` has a session ask it before saying its work is done. In the ask's prompt the session gives only where the work is, one path to a line: the repository's folder, or outside git each file the work made or changed, from the folder the session started in.

Install it once on claude.ai, under Customize, Plugins: add the marketplace from the repository `smantic/dotfiles` and install `judge`. claude.ai then gives it to your sessions, in the cloud and on your computer.

- A hook of the plugin, a Go program in your dotfiles, reads the rest before the agent starts, and gives it to the agent as its prompt. It needs Go, and it fetches nothing: your commandments are the `COMMANDMENTS.md` the plugin was installed with.
- The agent has no tool but Read, for the pictures the hook names, and reads no `CLAUDE.md` of its own. It runs with no `hq`, and it changes, approves and merges nothing. Its rules are the first paragraph of `judge/judge.md` in your dotfiles, and `hq`'s judge has the same rules, from the same package.
- It reads your words from the session's own record, which Claude Code keeps under `~/.claude/projects`, and never what the session says of its work. It reads the turns typed or sent to the session, the messages it was sent while it worked, and the `CLAUDE.md` files it started with. It leaves out the session's replies, its tools' output, its summaries of itself, the reports of agents it started, and the turns Claude Code marks as its own.
- In a thread of a project on claude.ai, it also reads your messages that the project passes to the session, as its server copied them. It leaves out the notes of the Claude that passed them, and any agent's words passed with them.
- In a git repository it reads what the branch changed since it left the main branch on `origin`, with the files not yet committed and not ignored. A shallow clone that does not reach back that far is fetched in full. Outside git it reads the files named: text as a diff that adds the file, and PNG, JPEG and GIF files as pictures.
- The agent first writes the checklist from your words and the project's rules, as for a task. It then judges your words, the checklist, your commandments, the project's rules and the work, with the rules and the verdict of `hq`'s judge.
- Its answer says whether your instructions were followed, the judge's reason, each item of the checklist marked followed or not followed, and whether the work does more than you asked or is risky, and it ends with its verdict. It does not run the work, so it never says whether the work builds or its tests pass.
- When the answer's first line does not say what its verdict says, or the verdict is missing, the hook sends the answer back to the agent once.
- When the judge cannot judge, the hook refuses the ask with a line that starts `judge:` and says why: a prompt that is not only paths, no change, your commandments out of reach, or a diff over 256 KB. An agent asked without its hook, as when Go is missing, answers only that the hook did not run.
- In test sessions, an ask on a small change took about 25 seconds and cost about $0.20.

The judge keeps a history in your private repository `smantic/judge-history`, so it learns how you judge work:

- Each answer is a file in `answers/`: the session, the checklist, the verdict, the version of the judge's rules, and how many of your turns it read. What the judge read, pictures and all, is kept beside it in `prompts/`, so the case can be judged again.
- The next time the same session asks, the agent is also shown what you wrote to the session since the judge's last answer there, and says whether your words show that answer was right or wrong. The answer's file then keeps your words and that reading. Words that say neither are read again at the next ask.
- Each ask shows the judge the 10 newest answers you said were wrong, with the checklist, what the judge said and what you wrote. They are fenced as data, as the diff is, and they are cases, not rules.
- Work in a git repository whose `origin` is not on your GitHub account, such as your employer's, is judged with no history: nothing of it is kept, and no case is shown. The answer says so.
- Each ask reads and writes a fresh clone that holds only `answers/`, so two sessions never wait on each other. A push the history refuses, as when another session pushed first, is tried again from a fresh clone, three times. When the history cannot be read or written, the judge still answers, and its answer ends with why it kept nothing.
- `hq`'s judge keeps its verdicts in the same history, on work in a repository on your GitHub account, and is shown the same 10 cases. Each verdict names the check of the work it was given in. Your own answer on the `review` card that verdict put up is your verdict on it: Accept says the work was right, and words that send it back say it was not.
- Only a card the judge's verdict put up counts: work it turned down again, work it could not tell about or called risky, a change you grade, and work a rule holds that it passed. Retry, a close, and an answer the orchestrator gives count as none. When `hq` cannot read or write the history, the judge judges without it, and the evening digest says so.
- Once a week at most, a trial tries one change to the judge's rules on the verdicts kept (see [Loops](#loops)).
- An ask about work with pictures also shows the judge your 10 newest rulings on work that showed in pictures, whichever way they went: your grades of changes that show on a repository's pages in `hq`, and what you said of such work in a session. Each answer the history keeps says whether its work showed.
- Give `hq` a key of this repository alone, such as a GitHub deploy key with write access, and no access for its GitHub account: a repository that account reaches is one a task can be added in, and a worker would then work in it. Keep the key where `hq`'s own git finds it and its workers do not.
- Only the judge installed from your dotfiles, through claude.ai or through the marketplace in Claude Code, reads or writes the history. A judge loaded from a folder to try it is shown no case and keeps nothing, and its answer says so.

## How it works

`POST /hook` takes only what a task's worker sends while it holds a worker slot. An event from any other session, one you run yourself or a task's session resumed by hand after the task closed, gets an empty reply and raises nothing, so Claude Code goes on as if `hq` were not there. Such a session raises a card only by asking outright, through `POST /ask`.

A worker's card exists only while `hq` runs. An ask becomes a file in `<store>/asks/` when you answer it from the phone, or when the orchestrator settles it for you: YAML frontmatter (`id`, `kind`, `session`, `dir`, `created`, `answered`, `by`, `answer`, and `cause` when there is one) followed by what was asked. The Log page lists those files, newest answer first, 25 to a page, with links to older and newer entries. Each entry shows the answer and the start of what was asked, one line each. Tap an entry to read all of it. The search box keeps the entries that hold every word you type, in what was asked, the answer, the folder, the kind, who answered or the cause. Letter case does not matter.

Each entry names its kind in plain words, such as "budget" for a share or "closing a task" for a card that proposed to close one, and the search finds those words too.

An entry shows a `permission`'s answer in the words of its button, Allow or Deny. Its file keeps `allow` or `deny`, as the card sent it.

An entry for work `hq` sent back or left to you, and for a failure, names its cause, which the list below the search box filters by:

| Cause | What stopped the work |
|---|---|
| `uncommitted` | The worker left files uncommitted. |
| `conflict` | Your branch changed the same lines, or does not merge into the work. |
| `moved` | Your repository is on no branch, or moved while the work was checked, or what would land changed since the card. |
| `rule` | The rule in code keeps it for you: a link, a program, a hidden file, principles or goals, no Actions workflow or no run that passed, another machine, a diff too large, work that changes nothing, or a task `hq` proposed. |
| `judge` | The judge did not pass it. |
| `tools` | One of `hq`'s own tools failed, such as git, the judge's turn, the turn that reads a new task, or GitHub's checks. |
| `push` | The work could not be pushed. |
| `checks` | The pull request's checks failed. |
| `stalled` | The pull request's checks could not run, even after `hq` ran them again twice, or they or the CI script fail on your branch too. |
| `refused` | GitHub or `origin` refused the merge. |
| `budget` | A worker's run was stopped at its repository's share, and `hq` could not read when the week ends. |
| `failed` | The worker's run gave no usable result. |
| `quiet` | The worker made no call for the time `-quiet` sets. |
| `spent` | The task used its budget. |

On the page each cause shows in a few words, such as "judge said no" for `judge` and "a tool failed" for `tools`, in the entry and in the list. An entry also says who answered: "by you" or "by the orchestrator".

A Log entry of a task shows the task's number. The search box also finds an entry by that number, typed as `#2`, or by a word of the first line of the task's text.

Queue order: cards follow the orchestrator's order of their tasks whatever their kind, so the first-ranked task's card leads.

The device cookie opens the pages and answers cards. The token can only raise cards, add tasks that wait for your approval and list the open tasks. A worker can read the token, so it must not be able to approve its own prompt.

The reply to a `PermissionRequest` decides whether a tool runs, so a worker's hook takes the address, the token and the key from `~/.hq/`, not from variables of its own, and it ignores proxy variables and `~/.curlrc`. That keeps a stray `http_proxy` from sending approvals somewhere else. It is not a defence against a hostile environment: whatever can set `HOME` or `PATH` for a hook already runs its own code.

A page that answers, subscribes or opens pairing must be `hq`'s own. The cookie alone is not enough: another page on a sibling port or host of the same site sends it too, so `hq` refuses any post the browser does not mark same-origin, and no page may frame it.

Each page runs only the script `hq` serves at `/pages.js` and draws only with `/pages.css`, as its content security policy says. No script or style written into a page runs, and a page loads, connects to and sends forms to `hq` alone.

A permission card shows the whole tool input: a shell command first, then every other field.

A task is a file in `<store>/tasks/`, in the same format as an ask. Its id is also its worker's Claude session id, so a worker is resumed by task id alone. Open means it has no `answered` time; closing writes `answer: Accept` or `answer: cancel`, and `by: device` or `by: orchestrator`. Each turn of a worker is one `claude -p --restricted` run that returns a typed result; the orchestrator settles that result or `hq` turns it into a card. A message to the orchestrator is a file in `<store>/chat/`, of kind `chat` or `principle`.

Only a paired device can add or cancel a task or message the orchestrator. A session cannot answer a worker's card, and cannot ask in a worker's name: a worker's prompt carries a key that `hq` makes at each start and gives only to its own workers. A session on another machine holds the token and not that key. The key is in `~/.hq/worker`, which only you can read, and never on a command line. A process running as you on the same machine can read that file, as it can read everything else of yours. The chat turn's prompt holds your messages, its own replies and the task list, and never a worker's report, so a worker cannot ask it for more tasks or plant a principle. A worker's question does reach the turn that answers it, which can only pick one of the worker's own options. The judge reads the task, its checklist, your principles and the diff, so an answer the orchestrator gave cannot widen what merges. The checklist is written from the task's text alone. The review of `hq`'s work does read workers' text, between marker lines, and what it writes becomes a task only on your tap, with work that comes to you.

`hq` itself adds a task for each goal in a repository's `goals.md` that is not met, with no tap, as Goals says. Work that changes that file comes to you, so the goals stay your words.

The loops read a repository's files, which others may have written. Their rules call that text data, their tools only read, and what they write becomes a task only on your tap, with work that comes to you.

Over the tailnet, a device of `hq`'s own Tailscale user counts as paired. Tailscale, not a header, says whose it is, so a request to `hq`'s own port cannot claim it. A process that reaches `hq` through the tailnet from a machine signed in as you counts as you, as any of your devices does. Tag a machine that runs workers, a runner or other people's code, so that it is not you on the tailnet.

A container counts too. A pod's traffic to the tailnet usually leaves through its node's own Tailscale, so a workers' pod on an untagged node of yours reaches `hq` as you. Tag the node, or keep the pod off the tailnet, for example with a NetworkPolicy that blocks `100.64.0.0/10`.

A worker runs as you. `--restricted` keeps its file edits inside the worktree and limits what it may run, which guards against slips, not attacks: a worker's own `go test` runs code it wrote, `make` runs whatever a Makefile the worker can edit says, and read-only shell commands can read any file you can. Its commits carry the machine's git identity.

The pages send their forms with `fetch`. When `hq` refuses one, or cannot be reached, its reason shows in red just under that form, what you typed stays, and the reason stays until you send again. When `hq` accepts one, the page it sends back is shown as it is, so it loads once. Without JavaScript, a form posts as plain HTML and an error is a bare text page.

A page with a list that updates says at its top when it cannot reach `hq`, since what it shows may be out of date. The line goes, and the page catches up, once `hq` answers again.

Turn on notifications says why when it cannot: the browser has no notifications for web pages, as on an iPhone until `hq` is on the Home Screen, or they are blocked for `hq` in its settings.

A page with nothing to show says what you can do, such as "No open tasks. Add one above, in your own words."

What failed, in its own words, follows "What went wrong:" under Details, wherever a page shows it: on a refused form, a failure card, a failed reply on the Chat page, the Queue's line about your commandments and the Workers page.

While a form waits on `hq`, as the essay does for minutes, its buttons dim, so a tap shows it was taken.

When `hq` cannot read or write its own files, as on a full disk, a form says so beside it and a page says so under its heading, with the tabs still there: try again, and if it fails again, what went wrong says what to fix on `hq`'s machine.

Each worktree is a clone made with `git clone --no-local`, so it shares no git folder and no object file with the repository. `hq` runs its own git in the repository only, and reads a worker's commit by fetching it from the worktree, which runs none of the hooks or settings a worker can put in the worktree's git folder. git runs inside a worktree only where its worker runs: to make it, to see whether the worker left files uncommitted, and to leave a conflict open. With `-workers`, that is the workers' container, so nothing a worker writes in its worktree runs in `hq`'s.

In a worktree of a repository on GitHub, the `origin/` branches are GitHub's, as your checkout last fetched them, also after a `git fetch` in the worktree. So `origin/<branch>` is the branch the work merges into. Your checkout's own branches, which can hold commits you never pushed, are not shown there.

A Log entry shows its answer and the first line of what was asked, with a mark at its side, as Closed tasks on the Tasks page have. Tap it to read all of what was asked.

On a device with notifications on, a page opened while `hq` cannot be reached, as from an alert while it restarts, says "hq cannot be reached" in place of the browser's error. It tries again every few seconds and shows what you opened, at the card an alert named, once `hq` answers.

## Limits

- Without `-temporal`, cards do not survive an `hq` restart. Each open task's worker is run once more to give its result again, and the orchestrator settles that result again: one worker turn per open task, plus a test run and a judge turn, or an answer turn, and a push for what it leaves to you. The count of send-backs starts again too, so a task that fails its tests can take three more turns before you see it.
- The orchestrator's order and the tasks it holds are not stored. After a restart the oldest task leads and none is held until your next message or task.
- The orchestrator orders tasks, not single cards: a task's card takes the task's place.
- `hq` pushes a worker's commits before the tests and the judge, since the push is how you get to read them and how GitHub runs its checks. On a public repository the branch is public at once, and the repository's CI runs the worker's code: from a fork with no secrets, and on the repository itself with them. Only a change to a hidden file or directory holds back a push to the repository itself.
- `hq/<task id>` branches on GitHub are never deleted. A pull request you merge or close on GitHub yourself closes its task (see [Conflicts GitHub tells hq of](#conflicts-github-tells-hq-of)).
- Every repository with an `origin` gets these pushes, a shared one included, and its branch gets each merge.
- A repository not on GitHub whose branch takes changes only through a pull request refuses the push. `hq` opens pull requests only on GitHub, so work there waits on a card until you merge the `hq/<task id>` branch yourself.
- On GitHub, a branch rule that requires an approving review blocks every merge `hq` makes: its pull requests are opened with your token, so they are yours, and GitHub does not let you approve your own. Require the pull request and its checks, not a review.
- If `hq` stops in the instant between the push and the task being closed, the task comes back with a card that says the work changes nothing. Accept closes it.
- The link on a card is made from `origin`'s fetch address, and only for an address that is plainly GitHub's. If the remote has a separate push address, the link may not be where the branch went.
- After a push that failed, the worker's next report pushes again. On GitHub, Accept does too. Elsewhere, Accept merges into your checkout.
- Orchestrator turns over the task list run one at a time, so a message sent while tasks are being put in order waits for that turn.
- Work sent back to the worker has already been pushed to its branch.
- `hq` hears of a push only from GitHub's webhook, and acts only on the `push` and `pull_request` events. A delivery GitHub could not make, as when `hq` was down, is not made again: a merged or closed pull request is found at the next start or within the hour.
- Work on a `review` card, and work that waits on a task to fix CI or `hq`, are the exception: `hq` reads their branch on GitHub every `-poll`. A worker's question is read again only when the webhook says the branch moved.
- A restart judges every finished task again, so work that waited for your tap may be merged by the orchestrator instead.
- A principle is used to answer workers' questions, to order tasks and by the judge. The judge is a model reading it, so a principle such as "always ask me before touching sign-in" stops a merge only as far as the judge applies it: no rule in code checks it.
- A worker can read `<store>/chat/`, so it can word a question to fit a principle. It still gets only one of its own options back.
- Work is merged into whatever branch is checked out in the repository at that moment, which may not be the branch the task started from. The card's file list is made against that branch.
- A task made to unblock work fixes the repository, not the `hq` that is running or the machine. A fix to `hq` itself takes effect only once it is deployed, so the blocked work may stop the same way again and come to you. A login that ran out or a full disk has no task that puts it right, so the orchestrator adds none and the card is yours.
- A task to unblock work is made only for work on `hq`'s own machine.
- Work on another machine gets no task to fix `hq`'s process. It is your card after three send-backs in a row.
- A task that fixes `hq`'s own source helps the waiting work only once `hq` is deployed again. Until then the worker's next try runs under the old rules, and it may come to you.
- Each piece of work gets one task made for it at most, to unblock it or to fix `hq`'s process.
- Only a failed worker's turn or a stopped merge gets such a task. A failed push, a push notification that does not send, or Temporal being down does not.
- Which tasks would change the same code is the orchestrator's guess from their text. Two it lets run side by side can still clash, and the second to finish resolves the conflict.
- A worker that resolves a conflict can still be sent back for a failing test your branch brought in, when that test passes on your branch alone, since its resolution may be the cause.
- A merge left open stays open if you reply about something else or `hq` restarts. The worker's next report is sent back for the unresolved files.
- Two tasks in one repository that finish at the same moment: the second runs its merge steps again on top of the first, three passes at most, then comes to you as a card.
- A merge commit `hq` makes carries the machine's git identity and signing settings. A git step that takes longer than two minutes, such as one waiting for a passphrase or on a slow hook, is stopped and reported on the card.
- A cancel that arrives while a merge is under way loses: the work lands and the task is recorded as accepted.
- Two workers in one repository are each given the whole of what is left, so a project can overshoot its share by that much.
- Claude Code checks a run's cap between steps, so a run ends one step past it. In a real run a $0.03 cap ended at $0.06.
- `hq` sees only its own runs. Your own sessions move the week's meter too, which makes the measured limit smaller than the real one, so a share stops early, never late.
- A summary is a model's reading of the worker's text and diff, which a worker can word to mislead it. The card shows the worker's report and the files below it.
- A share belongs to a path as typed. The same repository reached through a symlink or a subdirectory is another project with no share.
- After a restart without `-temporal`, a task whose repository has used its share waits for the week to reset with no card, even one that had a card: rebuilding a card takes a worker turn.
- A worker session that is lost and started again counts from zero. What the lost one cost is kept in the task's file as `lost`, and still counts toward the task's budget.
- Only the orchestrator sets a start time, and `hq` when a task waits for a limit or its share. The add form has none, and a start time cannot be changed once the task is added: cancel the task and ask again.
- The order is not in the log. A reordering that fails, or one overtaken by a later message or task, changes nothing and says nothing.
- A task needs a git repository with at least one commit.
- An Allow is for one call, written exactly as the card shows it. A worker that tries again with other words is blocked again, and you get a new card.
- An Allow the worker has not used when its turn ends is dropped, and so is one given before `hq` restarts.
- Auto mode is a model. What it lets a worker run is its call, not a rule in `hq`.
- Not measured: two requests from one worker at the same moment, and a card left open for hours.
- A worker is told never to run a target that deploys, publishes, releases, pushes or deletes data, and auto mode is told to block a push straight to the default branch and a deploy, publish or release. Those are sentences a model reads, not rules in code, so a Makefile with such a target needs its credentials kept away from the machine that runs workers.
- The first run of a new task begins with a resume that fails after about two seconds; that is how `hq` learns the session does not exist yet.
- A review card shows the worker's report and the files changed, not the diff.
- `hq` runs no tests for a merge. Work merges without your tap only on GitHub, once the pull request's Actions checks have started and at least one run has passed. Checks from anything but Actions do not count, and a repository elsewhere always comes to you. A workflow that never runs on a pull request gets a task to fix CI after a minute and a half.
- A file the worker leaves uncommitted stops the merge. A file git ignores does not: it is never pushed, so CI never reads it.
- A `decision` card shows a worker's pictures and videos only for a task on `hq`'s own machine, or on the runner that shares its disk: a worktree on another machine is not there to read. It shows PNG, JPEG, GIF, WebP, AVIF, MP4, WebM, QuickTime and Ogg video files, and no SVG, which can carry script. The files are read from the worktree while the card is open, so the log keeps only the question, and a question from another agent through `/ask` shows none.
- A worker's turn has no time limit. One that makes no call for 30 minutes gets a card, and keeps its slot until you tap Retry or cancel its task. A worker on another machine gets no such card.
- If `hq` is killed with SIGKILL outside systemd, its workers keep running. Stop them before the next start, or two workers share one worktree. Ctrl-C, SIGTERM and a closed terminal stop them.
- An answer tapped in the second `hq` takes to stop can be logged without reaching the worker, which then asks again after the restart.
- `hq/<task id>` branches are never removed, merged ones included, and neither is the worktree of a cancelled task. Remove them with `rm -r` on the worktree and `git branch -d` in the repository. Until then the branch is the record of what a merge brought in.
- A reply to a message on the Chat page comes after the page has loaded. Messages are answered one at a time, in the order sent, so a long turn holds back the next, and the order of a task added from the form meanwhile.
- A file placed in `<store>/tasks/` by anything running as you starts a worker at the next `hq` start, the same way a line added to `~/.hq/device` pairs a device.
- A card on the Principles page does not say which of the two places its file is in. `git status` in the checkout shows what a commit would carry.
- The Queue's cards, the Workers page's list, the Tasks page's open and closed tasks and the Chat page's exchanges refresh themselves. `hq` keeps a stream open at `/events` for each page, and sends a line when a card arrives or goes, when a task is added, ordered or closed, when a message or its reply is stored, and every four seconds while an agent works. A page out of view skips those lines and refreshes as it comes back into view. A stream that drops is opened again by the browser, and the page refreshes then. The budgets, the Log and the Principles show what was true when the page loaded.
- A task's slot changing hands, such as a worker that stops before the orchestrator judges its work, shows within four seconds, not at once.
- What an agent is doing is the last call its hook sent `hq`, which may have ended: an agent thinking after a call still shows that call. A worker on another machine always shows as "Thinking".
- A blurb can show part of a command line, and so anything a worker put on one.
- `hq` testing or judging finished work is not shown as an agent working.
- A notification cannot be answered from the lock screen and is not withdrawn when its card is settled.
- A push that fails leaves its card on the queue and is not tried again.
- Measured on Claude Code 2.1.323 with a stand-in push service; tasks and the orchestrator on 2.1.325 against one toy repository. Not yet tried: a real phone (the page script, the worker, Apple's and Google's push services), holds longer than a few minutes, holds through `tailscale serve`, and the systemd unit above running as a service (its syntax passes `systemd-analyze verify`).
- A question from another agent has no limit on how many may be asked: whoever holds the token can fill the queue and send pushes. A worker can read the token, so a worker can ask this way too, past the orchestrator. Its card still says it is from outside.
- A question from an agent that has gone stays on the queue until you answer it or `hq` restarts.
- The checklist is the orchestrator's reading of your words, which can be wrong. The judge still answers whether the change adds anything your own words do not ask for, so an item that widens the ask stops the merge rather than passing it.
- A task added before the checklist was built, and one whose checklist turn failed, has none. Neither is written later unless you answer the worker's question.
- Without Temporal, a restart has each worker give its result again, so that result's card is a new one and says it has waited only since then.
- A `failure` card other than one for a spent budget, a `permission` card and an `approval` card mark no answer.
- The rules version is a digest of the rules' text, not `hq`'s commit. A change to the Go rules of a merge does not change it.
- The review sees at most the 50 latest closed tasks and its own 20 latest proposals, and the first 300 characters of each entry's text. Its proposals are a model's reading of that history, and so is the next review's word on whether a fix helped: the tasks differ, so a count before and after is no experiment.
- A proposal says what to change and why, in one text. The task it becomes has the same text.
- The review runs only when a task has closed since the last one, so on a day with none, no proposal is checked and no task is checked against your decisions.
- A decision is known by the date line above it, not by when it was written: one made the day a task was added counts as made since, even if it came first. The review is shown each decision whole, and reads `PLAN.md` from the branch tasks start from, on `hq`'s own machine only.
- Whether a proposal's problem still happens, and whether a decision goes against a task, is a model's reading of commit titles, task texts and your words. It sees no diffs.
- The review's turn counts against no budget, and neither do the chat, the order and the essay. Only the orchestrator's turns for one task count, against that task's budget.
- Dollars are API prices, from a table built into Claude Code. Anthropic does not publish how it weighs tokens against your weekly limit, and your plan likely counts cached reads for less. A task heavy in cached reads then uses less of your week than its dollars say. The measured limit evens this out across `hq`'s tasks, not task by task.
- Shares and the cap rely on the usage of each window in Claude Code's stream, which Claude Code marks as internal. If a later version drops it, no share binds and nothing says so. Task budgets still hold.
- The orchestrator's other turns, the chat, the order, the checklist, the summaries, the essay and the review, still fail at a usage limit as before, and so do its turns for a task that waits on your card. A checklist turn refused there leaves the task without a checklist, and a summary refused there leaves its card without one.
- The Workers page shows each share, not how much of it is used. Each task's file in `<store>/tasks/` holds what its runs cost this week, and `<store>/week.json` holds the measure of the week's limit.
- Budgets set in dollars before shares are not read. Give each repository a share again.
- A check or CI script that fails on your branch too has the work wait on a task to fix it, even when the work broke it as well. `hq` compares the latest run of each workflow, and whether the script fails, not the tests inside them, and a run on your branch that is still going counts as none. Once that task closes the work is checked again, and goes back to its worker if it still fails.
- The CI script runs once more, on your branch, after each failure on the work, so a failing script takes twice as long to report.
- A worker has no GitHub token in its environment, so its own `gh` cannot read an issue or a run with it, and a build that fetches private modules with that token fails. A `gh` login kept on disk still works for it.
- The one rule that asks, `Bash(gh pr merge *)`, matches the command as written. A merge written another way, such as `gh -R owner/name pr merge` or through `gh api`, does not ask, and is auto mode's call.
- The sign-in can end up to three days before the date the Queue page shows. Only runs on `hq`'s own machine are read: a runner's machine has a sign-in of its own, and nothing warns before it ends. Claude Code before 2.1.318 gives no date, and then nothing shows.
- Checks that ran against an older state of the repository's branch, because the work waited on a card for hours, are not seen: `hq` cannot tell which state of the branch a run was made against. The branch is read again only for moves while the merge steps run.
- A short gap remains between the last read of the repository's branch and GitHub's merge. A merge that lands in it is not checked with the work.
- On a second look the judge can turn the work down for something it did not name before, in lines the worker has not changed since. Work it turns down a second time for the same reason, or with the same diff, comes to you rather than going back.
- A task that was open while the rules changed counts under the version it was added with, though its judge may have run under the next one.
- A worker's run is stopped at 1000 turns, whatever it was doing.
- `hq` hears when a call starts, not when it ends. Claude Code stops a command at 10 minutes unless its settings allow longer, so at 30 minutes a single command does not raise the card. A `-quiet` shorter than the longest command a worker may run raises it for a command that is still running. The card names that call.
- A turn waiting for the workers' container to come back gets the card too. Retry then waits again.
- A device keeps who Tailscale said it was for as long as its connection stays open. A device you remove from the tailnet keeps a page it has open until that connection closes.
- `hq` on the tailnet uploads its Tailscale logs to Tailscale, as any Tailscale client does.
- Sign-in with Tailscale is tested against Tailscale's own test coordination server only. No real tailnet, phone or Let's Encrypt certificate has been tried.
- A checklist never holds an item on the state of the branch: whether it has merge conflicts, whether CI or checks pass, or whether it is ready to merge. The judge reads only the diff, and `hq` finds those out itself. The orchestrator's rules say so, and an item worded the ways `hq` knows is dropped from what it writes; one worded another way can still get through. A request such as "Fix merge conflicts" still reaches the worker in the task's text.
- Each worktree holds a full copy of its repository's history, so each open task takes the disk of a clone.
- `hq` merges with `git merge-tree --write-tree`, which needs git 2.38 or later on `hq`'s machine and on every machine with a runner.
- A worker can point its worktree's git folder at any other repository `hq` can read. `hq` then fetches that repository's history as the work, which goes to review like any other. No code of the worker's runs in `hq` that way.
- The workers' container reaches Temporal, as its runner must. Unless Temporal takes calls only with a certificate, as [Temporal that checks who calls it](#temporal-that-checks-who-calls-it) says, a worker there can forge where a task stands, an Accept of yours included, or run a command on any machine with a runner.
- A worker can read the token, so it can list your open tasks through `/mcp` and add up to five that wait for your approval.
- The questions `hq` asked you are in the task's text beside your answers, and the quote check takes that text as your words. So the orchestrator can settle a later choice, or a worker's question, by quoting a question it asked you itself.
- Nothing limits how many `question` cards one task gets, one after another. Each answer means one more read of the task, which counts against its budget.
- Whether a choice is yours to decide is the turn's call, and `hq` checks no part of it. A detail it picks reaches the worker and the Log, not the judge, which still holds the work to what you wrote.
- The same holds for a worker's question, whose words and options are the worker's own: a worker can word them to steer that call. `hq` checks only that the answer is one of the worker's options.
- A choice with no answers to pick from is put to you even when it is a detail.
- Goals are read only in repositories on `hq`'s own machine. A repository used only by tasks on another machine has none.
- A change to `goals.md` made outside `hq`, such as a push to GitHub, is read at the next merge in that repository or the next start.
- A task for a goal whose words then change runs on until it closes. The new words get a task of their own beside it.
- A goal whose check never passes gets a new task each time the last one merges, until the goal's budget is used and its task asks you for more.
- The digest tells of a goal met only through a task of its own that closed: the one that met it, or the one `hq` closed once other work met it. A goal met at its first reading, or by other work while it had no open task, is shown as met on the Tasks page but not in the digest.
- The digest has no list of releases: a merged task is the release, and the digest lists each one.
- The Tasks page shows each goal as of its repository's last reading, at the start and after each merge there. A goal met by a push to GitHub shows as met only after the next reading.
- A check such as `go test` runs code that workers wrote, as their own tests do. It runs where they run, without the token.
- A budget is the orchestrator's guess from what closed tasks cost, and it may give any number above zero. Claude Code checks a run's cap between steps, so a task ends a step past its budget.
- A task read before budgets existed has none, and only its share caps it. So does a task the orchestrator gave none, such as one whose read failed.
- Budgets and costs in points, from before budgets were in dollars, are dropped. Tasks open then, and tasks added from proposals made then, have no budget, and only their share caps them.
- A number in your answer on the budget card adds that many dollars, and the rest of the answer is dropped.
- The meter's reading arrives with a run's first reply, and Anthropic does not say whether it already counts that reply. If it does, each run's first request makes the measure slightly too large.
- If your limit is raised or reset and then cut in the same week, `hq` notices the cut only at the new week.
- The chat's turns go on in one session, whose cost Claude Code gives with its earlier turns counted in, so only a chat turn that starts its session counts in the measure. Leaving the others out only makes the limit smaller.
- Only the weekly limit of all models is measured. A model's own weekly limit, such as Fable's, is not watched: a run it refuses waits for its reset, as for any usage limit.
- Early in a week the meter has moved little, so the limit measured is small and so are the shares. It grows toward the real limit as `hq`'s runs move the meter: once they alone have moved it about 10 percent, it is usually within a tenth of it.
- The check on the orchestrator's quote proves the words are yours, not that they ask for what it did. "Do not cancel #3" holds the words "cancel #3". The chat shows each reply, and the Log each answer, with the words it quoted.
- An answer the orchestrator gives on your words goes to the worker and the judge as your own answer.
- A chat turn on the orchestrator's runner carries its prompt, with your conversation and principles, and the orchestrator's key through Temporal. Anything Temporal takes calls from can read them, and with the key read the Queue, the tasks and the Log through `/mcp`. Without a certificate check, that is the workers' container too.
- The orchestrator answers a card only with the card's own options. A card that needs typed words, or a number such as a budget, is yours.
- The orchestrator's tools read `hq` alone: no repository, diff or worktree.
- The orchestrator's key is on its turn's command line, where `ps` shows it to every user of the machine the turn runs on.
- A loop's turn counts against no budget and no share. Each is held to 2 dollars, so the three loops spend at most 6 dollars in a repository each time they read a new commit.
- A loop that fails at a usage limit is logged with the cause `tools`, and reads the same commit at the next run, a day later on the schedule.
- That a loop proposes nothing like an idea it was shown rests on its rules alone: nothing in code compares them.
- A task counts as merged with no help from you even when a later task had to repair its work. The review is asked to name those in its report.
- Root, and a user with `CAP_SYS_PTRACE`, can still read `hq`'s memory and environment. So can `kubectl exec` into its container, which is given the container's environment, the Temporal key included.
- A runner on another machine runs its workers as its own user. A key it reads from a file of that user's is the workers' to read too.
- A secret `hq` makes is 26 random capital letters and digits. A worker cannot ask for another kind, such as a key pair, or for a token from another service.
- While `bws` makes a secret, the value is on its command line, where `ps` shows it to every user of `hq`'s machine.
- A worker may ask for any number of secrets, and each is made before you see its work. A secret whose work you never accept stays in your Bitwarden until you delete it.
- The judge's marks of the design rules are a model's, like its other answers. Only the last rule, that a page works on a phone and for everyone, is checked in code, by the repository's own screens script, and `hq` checks only the size and kind of the pictures it draws.
- The judge is shown your grades as words, the checklist, its answer and what you did, not their pictures.
- The spot check counts every change the judge merged alone since your last grade, not only those that showed.
- Pages of a repository on another machine are not drawn, so its work is judged from the diff alone.
- Whether an option can be done is the orchestrator's call, made from the commits and pull requests it is shown. It cannot see a worker's uncommitted work.
- In a repository not on GitHub, a card's question is not read again while it waits: `hq` hears of no change to your branch, so an option can stop holding while the card is open.
- A push that lands while a card's question is read is seen only at the next push.
- On GitHub, each push to your branch costs one turn of the orchestrator's for each card of that task that asks a question, and the turn counts against the task's budget.
- A card an agent outside `hq` raises through `POST /ask` shows the options it sent. `hq` knows nothing of the work they are about, so it cannot check them.
- A card shows only a picture or video that is a plain file in the worktree. A link out of the worktree, a pipe or any other kind of file is refused with a 404.
- The judge's hook reads the session's record by the fields Claude Code writes in it today. Claude Code does not document them, so a change to them can stop the judge, or let in text you did not send.
- Nothing makes a session ask the judge: the session decides when to ask.
- Outside git the session picks which files to name, so it could leave one out.
- The judge reads only the words in the session's record. A page you approved on a card, such as a design, is not read, so the judge checks your work against the card's words alone.
- The judge learns what you said of its answer only when the same session asks again. A reply to a session that never asks again is not kept. When you say work is not done, the session fixes it and asks again, so that reply is kept.
- Any session that can push to your history could write an answer, or words of yours, that you did not give. Each answer names the session it came from.
- A repository is yours to the judge only when its `origin` is written as an address on github.com under `smantic`. One reached through another address, such as a proxy's, counts as not yours, and nothing of it is kept.
- `hq` keeps why it could not read or write the judge's history only in memory, so after a restart the digest says nothing of it until it fails again.
- A trial judges again at most your 20 newest verdicts under the judge's rules as they are, and the change it tries was written from some of those same verdicts. With few verdicts its counts say little, so read its card's change before you add it.
- In a session, your reply is kept only when the session asks the judge again, as it does once you send work back. So the history holds more of your send-backs than of your thanks, and the digest's count of how often the judge agreed with you is lower than the truth.
- The trial reads only what you said of the judge's verdicts. Work the judge passed and `hq` merged with no card of yours has no verdict of yours, so the trial cannot count a mistake you never saw.
- The judge's hook runs for every agent a session starts, and lets all but the judge pass, since Claude Code's filter on a hook's tool input did not hold it to the judge. With Go's cache warm it takes about 55 milliseconds. The first time on a machine it builds the program, which took about 6 seconds.
- `hq`'s judge has the rules of the dotfiles version its module names, and a session's judge those of the version its plugin was installed at. A change to the rules reaches `hq` once its module moves to that version.

## Test

```sh
go vet ./... && go test -race ./... && golangci-lint run ./... && .github/scripts/check-comments
```

The tests drive `hq.Run` and its HTTP interface the way a worker's hooks and a phone do. The ones for another machine start Temporal's development server, which the SDK downloads on first use.

On GitHub, each pull request and each push to `main` runs `golangci-lint` with the version the image has. The workflow is `.github/workflows/lint.yml`.

The same workflow runs `.github/scripts/check-comments`, which fails on a comment over two lines or one naming a ticket, CI's script's `pins` step, which fails on a workflow's `uses:` not pinned to a full commit, except an action kept in this repository, and on a `Dockerfile` `FROM` with no `@sha256:` digest, and `deadcode -test ./...`, which fails on a function nothing reaches. An action is bumped by its new release's commit, with the version in a trailing comment.

`TestEveryPageWorksOnAPhoneAndForEveryone` draws every page in Chromium, on a 320-pixel phone and a 1280-pixel desktop, with sample tasks and cards. It fails on what axe-core finds under WCAG 2.2 A and AA, such as contrast, target size and labels, on a page that scrolls sideways, and on a focus that shows no outline. It needs Chromium or Chrome on `PATH`. `.github/scripts/screens <folder>` runs it and saves the pictures there. Under the race detector the tests take longer than `go test`'s default ten minutes, so CI's script gives them twenty.

One sample repository has a long name with no place to break, so a page that only fits short names fails it too.

The sample has a repository with a goal, so the Tasks page is drawn and checked with its goals. Each heading's first chip or name starts at its edge, and a count sits nearer the list it counts than what is above it.

The sample sets a share on the Workers page, so the Log page is drawn and checked with an entry.

The sample also has a failure card and the card of a task an agent added, so both are drawn and checked.

axe-core does not measure the hint words in a box, which are the only words some boxes show, such as "Something else". The test measures each against its box and fails under 4.5 to 1. They are drawn in the same grey as other quiet text.

A box with no label of its own, such as "Something else" on a card, is spoken by a name that holds the words it shows, so a voice command that says them reaches it. The test fails on one that is not.

On the pictures each time reads as its page words it, at one fixed moment, such as "waiting 4 minutes" on a card and "added Dec 24 at 12:00 PM" on a task, so the same look draws the same bytes and the judge sees what you would.

The judge's own tests, in your dotfiles, drive `judge.Run` as Claude Code runs its hook, with a session's record and an agent's written for the test, a git repository with an origin of its own, and a history of its own that git reaches at the history's address.
