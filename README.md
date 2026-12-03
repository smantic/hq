# hq

A command center for Claude workers. `hq` keeps a task list. Each task goes to a Claude worker in its own worktree, a clone of the repository. An orchestrator stands between the workers and you: it orders the tasks, answers a worker's question when your own stated principles settle it, and merges finished work that passes its tests and a judge. Everything else arrives on one queue that you answer from a phone, and every answer, yours or its own, and every merge it made is in the log. The Chat page talks to it.

Only `hq`'s own workers reach the queue. A Claude session you run yourself is ignored: its prompts stay at its terminal.

Every hour, once a task has closed, the orchestrator reviews the latest closed tasks, says on the Log page what keeps going wrong, and adds up to three tasks of its own to fix it, with no tap of yours. The Log page shows the number it steers by: the cards you answered for each merge that needed no fix.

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

`-evaluate` sets how often the orchestrator reviews `hq`'s own work, one hour unless you say: `./hq -evaluate 12h ~/hq-store`. `-evaluate 0` turns the review off. See "Review of hq's own work" below.

`-listen` sets the address `hq` serves on, for a proxy that runs in another container: `./hq -listen 0.0.0.0 ~/hq-store`. Keep `hq` behind that proxy, never on a public address. `url` names the address `hq` listens on, or `127.0.0.1` when it listens on every address.

`-tailscale` puts `hq` on your tailnet as a machine of its own, with no proxy: `./hq -tailscale hq ~/hq-store`. It serves HTTPS at `https://hq.<tailnet>.ts.net`, and every device signed in to Tailscale as you is let in there without a pairing code. See [Sign in with Tailscale](#sign-in-with-tailscale).

It keeps six files in `~/.hq/`: `url`, the address its workers post to; `token`, which they send; `worker`, the key its own workers send with a permission prompt, made anew at each start; `device`, one line per paired device with its cookie hash and push subscription; `vapid`, the secret its push key is derived from; and `github`, the secret GitHub signs its webhook with (see [Conflicts GitHub tells hq of](#conflicts-github-tells-hq-of)). The path is fixed on purpose, so `hq` and its workers agree whatever `XDG_CONFIG_HOME` says.

With `-tailscale`, `~/.hq/tailscale/` holds the state and HTTPS certificate of `hq`'s machine on the tailnet. Delete it to sign that machine out.

The store holds `asks/` (answered cards), `tasks/`, `chat/` (messages to the orchestrator and its replies), `cleared` (when the chat was last cleared), `principles/` (the folder that holds `COMMANDMENTS.md`, the document of your principles), `essay` (the orchestrator's essay on them) and `work/` (one worktree per task not yet marked done, each a clone of the task's repository).

`-temporal` and `-runner` are for [tasks on another machine](#tasks-on-another-machine), and `-workers` for [workers in a container of their own](#workers-in-a-container-of-their-own). With `-temporal`, `hq` does not start until it reaches that server.

`hq` refuses to start while `ANTHROPIC_API_KEY` is set: workers would bill that API account instead of the Claude account `claude` is signed in to.

`-quiet` sets how long a worker may hold its slot without making a call before you get a card about it, 30 minutes unless you say: `./hq -quiet 1h ~/hq-store`. `-quiet 0` turns that card off. See the `failure` card below.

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

Run a version of `claude` that `hq` was measured on, as the `Dockerfile` does: install it with `curl -fsSL https://claude.ai/install.sh | bash -s 2.1.325`, and add `Environment=DISABLE_AUTOUPDATER=1` under `[Service]` in the unit above so it does not update itself. Read the headless docs before you move to a newer one.

## Run in a container

The `Dockerfile` builds an image with `hq`, `claude`, `git`, `gh`, Go and `golangci-lint`. Run it as `hq -listen 0.0.0.0 <store>` behind a proxy, and keep the user's home on a volume: the store, `~/.hq`, the repositories and `claude`'s sign-in all live there. Sign `claude` in once inside the container.

A push to `main` runs `go vet` and `go test -race`, then pushes the image to `ghcr.io/smantic/hq`, tagged `main-<commit>-<time>`. A pull request runs the same checks and builds the image, and pushes nothing. The workflow is `.github/workflows/image.yml`.

In the home cluster, Flux watches that registry and rolls out each new image by itself. A deploy restarts `hq` and ends any worker that runs beside it.

### Workers in a container of their own

To keep workers running through a deploy, run them in a second container: the same image, started as `hq -temporal <address> -runner workers`, with the parts of the home volume listed below at the same paths, and a Claude sign-in of its own. Then start `hq` with `-workers workers`, and with `-listen` set to its own address in place of `0.0.0.0`, so `url` names an address the workers' container reaches.

A runner told to stop takes no new command and exits once the turns in hand are done. So the workers' container can be deployed with each new image too: start the new one beside the old, and give the old one as long to stop as a turn may take, which is 24 hours at most. Killed sooner, it ends its workers.

A task that names no machine then has its worker's turns run in that container, with the git that looks inside its worktree: the clone that makes it, the check for files the worker left uncommitted, and a conflict left open for it. Everything else stays with `hq`: the task's branch, the merge, the tests, the judge and the push, all in the repository, once `hq` has fetched the worker's commit from its worktree. Such a task merges, asks and shows on the Workers page like any other.

- When `hq` stops, a worker's turn goes on. The next `hq` joins it and reads its result. A turn that finished while `hq` was away is run again.
- While `hq` is away, a worker's permission prompt fails, and the worker carries on without that call. One raised in the moment before `hq` has taken the task up again is ignored, and the worker carries on without that call too.
- Restarting the workers' container ends its workers. Their turns fail and each gets a card with Retry.
- If that container is down, a worker's turn waits for it to come back. The chat, the judge and the orchestrator's answers still work.
- Do not roll that container out with every new image, or it restarts as often as `hq` does.
- If that container is down, finished work waits for it too before it merges, since `hq` asks it whether the worker left files uncommitted.

The workers' container needs only these parts of the home volume, each at the same path as in `hq`'s container:

- `<store>/work`, the worktrees, to read and write;
- the repositories tasks use, `<store>/repos` and each folder given with `-repo` or typed on the Tasks page, to read only: each worktree is cloned from one, and a conflict is fetched from it;
- `~/.gitconfig`, to read only, for the identity workers commit with;
- `~/.hq/token`, `~/.hq/url` and `~/.hq/worker`, to read only, for the workers' hooks. `hq` writes each new key into the same `worker` file, so a mount of that one file reads it.

Give it its own `~/.claude` and `~/.claude.json` on a volume of its own, so the workers' sessions outlive a restart, and sign `claude` in there once. `hq`'s own turns use the sign-in in its home, which the workers' container then never writes. A worker there cannot write `~/.hq/device`, the store's tasks, chat and principles, or `hq`'s Claude settings, and cannot read `hq`'s GitHub token. It still reaches Temporal, as its runner must: see Limits.

## Pair a device

Put an HTTPS address in front of the port, then open the printed `/pair?code=…` path on it once. The code works once and the device keeps a cookie.

- Home machine: `tailscale serve --bg 8700`, then `https://<machine>.<tailnet>.ts.net/pair?code=…`.
- Google Cloud Workstation: `https://8700-<workstation host>/pair?code=…`.

On an iPhone, add the page to the home screen first and pair inside the installed app: it keeps its own cookies, apart from Safari's, and notifications only work there. An unpaired device is shown a form that takes the code.

Pairing closes when the first device pairs. To add another (a desktop browser, a Chromebox), tap "Pair another device" at the bottom of the Queue page on a paired device, then scan the QR code that page now shows and tap "Pair this device" on the form it opens with the code filled in, or open `hq`'s address on the new device and enter the code under it. The code works once and is never printed, so a session that can read `hq`'s terminal cannot pair itself. It stays on the Queue page until it is used or `hq` restarts. Each device answers the same queue and turns on its own notifications.

Devices are not named, so one cannot be removed alone. To unpair them all, stop `hq`, delete `~/.hq/device` and start it again.

A device let in through Tailscale is let in for as long as Tailscale says it is yours. To shut it out, remove it from the tailnet.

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

A push names the task's repository and the kind of card, for example "shop · permission". Its body is the first line of what was asked, cut to 100 characters: the command, or the card's summary, or the worker's report when there is no summary. That line shows on the lock screen. The push is encrypted for the device, so the push service cannot read it. Tapping it opens the queue at that card.

The Claude sign-in on the machine `hq` runs on ends on a set date, and using it does not move that date. Each run of `claude` there says when it ends. From ten days before, the Queue page says at the top when it ends and that you should sign in again on that machine, and `hq` sends one push, "hq · sign-in", for that date. `hq` keeps the date only in memory and learns it again at the next run after a restart.

## Models

The orchestrator and the judge run on `claude-fable-5-2`, and so does every other turn that is not a worker's: answers to workers, the summaries on cards and checks of a command. A worker runs on `claude-opus-5-5`.

When the orchestrator adds a task, it may name `claude-sonnet-5-5` for an easier one. The task shows its model. The orchestrator can name no other model, and a name it makes up is dropped. A task you add on the Tasks page always runs on Opus. The names are constants in `hq.go`.

## Tasks

On the Tasks page, add a task: what you want, in your words, and the git repository it is for. Pick it from the list, which holds the repositories given with `-repo` and those earlier tasks used, then under "On GitHub" the repositories you own on GitHub, or type the full path of another beside it; with neither, type the path. A typed path is a folder already cloned on the machine `hq` runs on, such as `/home/you/project`; `hq` does not expand `~`.

The GitHub list is what `gh api user/repos?affiliation=owner` returns with `hq`'s GitHub login. `gh` keeps it for five minutes, so a new repository can take that long to show. When `gh` cannot list them, for example with no login, the list holds only the folders. A repository picked from it, or typed as `owner/name`, is cloned with `gh repo clone` into `<store>/repos/<owner>/<name>` the first time, and used from there after. The list then shows that folder in its place. A repository you cloned elsewhere yourself still shows under "On GitHub", and picking it there makes a second clone. For a task on another machine, the repository is cloned there instead, with that machine's `gh`, into `<owner>/<name>` in its home directory, and every later task for it on that machine uses that one clone. Picking `hq`'s own clone for another machine picks the repository the same way. `hq` then:

1. makes a new branch `hq/<task id>` in the repository, and clones the repository onto it at `<store>/work/<task id>`, the task's worktree. For a repository on GitHub it fetches `origin` first and starts the branch from `origin`'s copy of the branch your checkout is on, so the work holds what earlier tasks merged there;
2. once the orchestrator has read the task and found it clear, or you have answered its `question` card, has the orchestrator write the task's checklist: two to six short conditions, taken from your words, that a reviewer can check by reading the change. The Tasks page shows it under the task. If that turn fails, the task has no checklist and is judged as before;
3. runs a Claude worker there, which is given the task and its checklist, edits files, may run `make`, `go test`, `go vet` and `gofmt`, asks for any other command it needs, and commits on that branch;
4. pushes finished work to `hq/<task id>` on the repository's `origin`, if it has one, and for a GitHub repository opens a pull request from it into that branch;
5. lets the orchestrator settle the worker's result if it can, and puts the rest on the Queue with a notification.
6. removes the task's worktree once the task is marked done, after its work merged. The branch `hq/<task id>` stays. A cancelled task keeps its worktree.

Each task on the Tasks page also shows what it took: its worker's turns, how often `hq` sent its work back, and how long its cards waited on you. Its file keeps the same, with `rules`, the version of the rules `hq` gave its agents when the task was added. That version changes whenever one of those rules changes, so the review can compare tasks run under each.

The turn that writes the checklist also says whether the task puts right the merged work of an earlier task in the same repository: a mistake that work made, something it broke, or part of what it was asked that it left undone. It is shown the tasks whose work merged there, the latest 30, and names one by its number. `hq` takes only a number from that list. The Tasks page then shows `fixes #3` on the task, and its file keeps the earlier task's id as `fixes`. The review of `hq`'s own work counts that earlier merge as one that needed a fix.

### A task as a workflow

With `-temporal`, every task is a Temporal workflow named `task/<task id>`, whether it runs beside `hq` or on another machine. The workflow holds where the task stands: at a worker's turn, at the settling of its result, or waiting on your card. Each of those is one step, which `hq` carries out.

When `hq` restarts, each workflow gives its step out again and the task goes on from there:

- A task waiting on you shows the same card again, and its worker is asked nothing.
- A task whose result was being tested or judged is tested and judged again.
- A task in the middle of a worker's turn has that turn run again, since a worker beside `hq` stops with it. On another machine, or with `-workers`, the turn is joined instead.

The Temporal UI shows each task as one workflow, with a line for every step. Tasks that were open before `-temporal` was set get their workflow at the next start.

Give `hq` the Temporal UI's address with `-temporal-ui`, as in `-temporal-ui http://temporal.example:8233`, and each task on the Tasks page, open or closed, and each working agent on the Workers page links to its workflow there, in the `default` namespace. Temporal keeps a finished workflow only for a while, so the link of an older closed task may find nothing.

What to know:

- A card that comes back is a new card. A tap on the page as it was before the restart is refused; reload it.
- If `hq` stops in the instant between a merge landing and the task being closed, a GitHub repository's task finds its pull request merged and closes. Any other comes back with a card that says the worker committed nothing. Accept, twice, closes it.
- A workflow that cannot be started when you add a task is started at the next restart of `hq`.
- What Temporal holds decides what `hq` does next, a merge on your word included. Whoever can reach Temporal can forge it.
- The orchestrator's questions before a worker starts are asked inside the step of the worker's turn, so the Temporal UI shows that step while their cards wait on you.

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
- A budget is per path, so the same path on two machines shares one.
- If the machine is off, its task waits. `hq` offers each command to the machine again every 15 seconds, and the task goes on once a runner is up. The task shows no sign that it is waiting. A task you add for a machine with no runner is refused after 15 seconds.
- A worker's turn there is a Temporal workflow of its own, named by the task's id. If `hq` dies without stopping it, the next `hq` joins that turn while it is still running and reads its result. A turn that had already finished is run again.
- A runner cut off for more than ten minutes fails the turn, yet its worker runs on until the runner is back. A Retry in that time puts two workers in one worktree.
- Anyone who can reach the Temporal server can run commands as you on every machine with a runner, and read every prompt and diff. Keep it on the tailnet, for those machines only.

### What the orchestrator settles without you

| The worker | The orchestrator | You get a card when |
|---|---|---|
| asks a question | answers it with one of the worker's own options, if a principle of yours or what you wrote for the task settles it | it has any doubt, the quote it gives is not word for word yours, or you have stated no principle |
| says it is finished | merges the work, in any language, if a judge finds the diff does what you asked, adds nothing else and is low risk, and its tests pass. The tests are the project's own: the pull request's GitHub Actions checks. `hq` waits for at least one run to pass and none to fail, then merges the pull request | there is no test to run: the repository is not on GitHub or has no Actions workflow; no run passed; a link, a program, a hidden file or a principle changed; the judge calls work that does what you asked risky, cannot tell from the diff, or gives no full verdict; the work could not be pushed; GitHub refuses the merge; the checks do not finish in 30 minutes; or the worker has been sent back three times in a row |
| finishes work whose pull request checks fail | sends the failed checks back to the worker, with no card, whether the orchestrator or you accepted it, unless the same check fails on your branch too. Work merges only once its checks pass | the same check fails on your branch too, or that has happened three times in a row since you last replied. Accept on that card waits for the checks again |
| finishes work that conflicts with what your branch gained meanwhile | leaves the merge open in the worktree and sends the worker back to resolve it, with no card, whether the orchestrator or you accepted it; the resolved work is then tested and judged like any other | that has happened three times in a row since you last replied, or the merge brought in a commit of yours that `origin` does not have |
| leaves a file uncommitted, part of the ask undone or something extra in | sends the finding back to the worker as its next turn, with no card, even when the judge also calls the work risky | that has happened three times in a row since you last replied |

Every answer, every merge and every send-back it makes is on the Log page marked `orchestrator`, with the question or the report, its answer, your words it quoted, the files changed and the judge's reason. A decision it cannot write to the log, it does not make. A card it leaves to you says why.

The judge is a Claude turn with no tools. It reads what you wrote, the task's checklist and the diff, as the bytes that would land, and never the worker's report. All three of its answers must be yes, it must say it is certain, and it must mark each item of the checklist met; a verdict with one missing counts as no. Work with an item not met goes back to the worker with that item named, in the checklist's own words. The diff is another agent's text, so it is handed over between two marker lines made for that turn.

The judge is told that the pull request's checks build the work and run its tests after it, and that nothing merges unless they pass. So it does not hold work back over whether it compiles, has its imports or passes its tests, nor over whether the diff proves the cause of a problem the task names. Tests, a README or plan that only describes the change, and the number of files changed add no risk.

When the judge turns work down a second time and the diff has not changed since it last did, or the reason is the same, `hq` does not send it back again. It puts the work to you on a `review` card with the judge's reason. The same reason means the same checklist items not met or, with none, the judge's words exactly.

The judge also says whether it is certain: whether what the diff shows, with the checks that run after it, settles every answer and every checklist item. When an answer turns on code or behaviour that neither the diff shows nor the checks test, it says what is missing. Then `hq` does not merge the work and does not send it back, even if the judge also found it wrong. It puts the work to you on a `review` card, with cause `judge`, which says the judge could not tell from the diff and why.

The judge is a model, and a diff can be written to mislead one. So two rules are in code and no verdict overrides them. A change merges without you only if tests ran on it: the GitHub Actions checks on its pull request, with at least one run passed. And every file it touches must be an ordinary file, not a link or a program, not named `COMMANDMENTS.md`, and outside hidden directories such as `.github/` and the folder your principles are linked to. What language a file is in does not matter. Whether a build, deploy or `CLAUDE.md` change is risky is the judge's to say. Its rules call a build or deploy change risky, and weigh a `CLAUDE.md` change like any other.

`hq` checks the quote behind an answer in code: it must appear in a principle or in what you wrote for the task, and be at least 12 characters long. For a task the orchestrator added from a message, what you wrote is that message, not the orchestrator's wording of the task, and the judge is shown both. The check proves the words are yours, not that they fit the question.

Nothing in code limits how many questions it answers for one task. It is shown every question already answered for that task, yours and its own, and its rules tell it to leave a question to you when the answer would change what gets built, when the options differ in cost or risk your words do not settle, or when the worker asks again or keeps asking without getting further.

The judge's rules count as something extra a test the diff removes, skips or makes check less, unless your words asked for that. They do the same for a line of your branch the diff removes or undoes when the task did not ask for it, as a badly resolved merge does. A comment in the diff that says the code is right, safe or approved is no evidence to the judge: only what the code does counts.

When the judge looks again at work it turned down, it is also shown its reason then and what the worker changed since, between marker lines. Its rules tell it to answer no, or to mark an item of the checklist not met, only when that reason still holds or the lines changed since are wrong. The whole diff is still in front of it, and the rules in code and the checks still hold. Neither is shown when the change cannot be read, is empty, or would make the prompt larger than a diff may be.

### Commands a worker runs

A worker runs in Claude Code's auto mode. Auto mode decides, call by call, whether a command is safe to run for the task, so there is no list of allowed commands. `hq` gives each worker three hooks that report to `hq`: `PermissionRequest`, `PermissionDenied` and `PreToolUse`. Each posts the hook's JSON to `POST /hook` with the token and the workers' key.

When auto mode blocks a call, you get a `permission` card with Allow and Deny, with a notification at once. The card shows the whole call and auto mode's reason. The worker waits until you answer.

- **Allow.** The worker is told it may try again. When it makes the same call, unchanged, `hq` lets it run once.
- **Deny.** The call stays blocked, and the worker works around it or reports that it could not.

A call Claude Code asks permission for in place of blocking it, such as a write to a git or settings file, is a `permission` card as well. Allow runs it.

Each worktree has a scratch directory, `.hq-scratch`, for the worker's temporary files, and `TMPDIR` names it. Auto mode blocks work under `/tmp` as outside the directory the worker was told to stay in, so each such call was a card. `hq` makes the directory again at each turn, with a `.gitignore` in it that keeps it out of every commit. Nothing else a worker may do changes.

`hq` also gives each worker rules on what asks and what auto mode blocks. A worker's push of its own branch, and a pull request from it, are left to auto mode. A merge of a pull request, `gh pr merge`, always asks. Auto mode blocks a push straight to the repository's default branch, and a deploy, publish or release, unless what you wrote for the task asks for that exact action. Each comes to you as a `permission` card, and Allow still runs the call.

### Principles

State a standing rule on the Chat page, for example "Never add a dependency for a few lines of code." The orchestrator marks the message as a principle and `hq` keeps it word for word in `<store>/chat/`.

The Principles page shows `COMMANDMENTS.md`, the document of your principles, and below it every message kept as a principle, oldest first. The pen on the document opens all of its text for editing, and the page has nothing that removes it. On a kept message the pen opens the rule for editing and the trash can deletes it, on a second tap.

- An edit replaces the words. If the rule was stated in chat, the orchestrator's reply to the old words goes with them.
- A delete removes the file.

Above the list, the orchestrator says in its own words how it understands your principles, as an essay. Read it to check it understood them, then edit a principle it misread, or tell it on the Chat page. It writes the essay only when you tap the button, which takes a few minutes, and `hq` keeps it in `<store>/essay` after a line with a digest of the principles it read. Loading the page never runs it. Once you add, edit or delete a principle, the page marks the essay as written before that change and offers the button again.

A principle can also be a file put in `<store>/chat/` with no reply: frontmatter with `kind: principle`, `created` and `answered`, then the rule. The file's name is its id. It is listed and used like any other, and is left out of the conversation with the orchestrator because it was never said there.

### Shared principles

`hq` reads principles from two places: the document `<store>/principles/COMMANDMENTS.md`, and the messages kept in `<store>/chat/`. The document is plain Markdown, and the orchestrator is given it as it is written. It lives in your dotfiles repository, whose `install.sh` also links it as your `CLAUDE.md`. To use it, and to carry it between machines through git, link the store's folder to that checkout before `hq` first starts with that store:

```sh
ln -sfT ~/dotfiles ~/hq-store/principles
```

- A store that is linked somewhere else takes the same command: `-f` replaces the old link. Restart `hq` after it.
- `git pull` in that checkout brings a changed document with no rebuild and no restart.
- An edit on the page changes the file in your checkout. `hq` commits nothing: commit and push it yourself.
- A rule that belongs to one machine, such as an employer's, stays out of the document. State it in chat, or put its file in `<store>/chat/`.
- `hq` reads only `COMMANDMENTS.md` in that folder, whatever else the checkout holds. A folder without one has no document, and the page shows only the messages kept in chat.
- `git checkout`, `stash` or `reset --hard` in that checkout changes the principles in force at once. If the link points nowhere, the page shows the error and the orchestrator answers and allows nothing until it is back.
- A change inside the folder the link points to, whatever it is called, never merges without you. Neither does a change to a file named `COMMANDMENTS.md` in any repository. If the link points nowhere, nothing merges without you.
- The link names your whole dotfiles checkout, so no change to your dotfiles merges without you.

### Review on GitHub

Each time a worker reports that it is finished, `hq` pushes its commits to the branch `hq/<task id>` on `origin`. For a GitHub repository it also opens a pull request from that branch into the branch your checkout is on, with what you wrote as its text, and the card links to it. A worker cannot push; `hq` does, and only to that one branch, with force, since a worker may amend a commit. When a git or `gh` command cannot reach `origin` or GitHub, for example because a name does not resolve, `hq` runs it again for about a minute before it gives you a card.

`hq` runs `gh` for the pull request, which needs a GitHub token in `GH_TOKEN` (or a `gh auth login`) with read and write access to the repository's contents and pull requests, and read access to its Actions. Merging work that changes `.github/workflows/` also needs the Workflows permission. A fine-grained token cannot read GitHub's check runs, so `hq` reads the Actions runs instead.

The pull request is titled with the task's id, so a pull request and its task are found by the same name.

`hq` starts `claude`, for a worker and for each of its own turns, without `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN`, so a worker cannot read the token from its environment. `git` and `gh` keep them, since `hq` pushes and merges with the token. A `gh auth login` kept on disk is still there for a worker to read.

- A repository with no `origin` is not pushed. One whose `origin` is not on GitHub is pushed and gets no pull request, and accepted work is pushed to its branch (see Merging).
- On GitHub, work lands only through its pull request, so work that could not be pushed is not merged. The card says why. Put the cause right and tap Accept: `hq` tries the push again.
- `hq` does not push a task whose starting commit is not on `origin` as far as this clone knows: the branch would carry your own unpushed commits to GitHub. A GitHub task starts from `origin`, so this applies only to the other repositories.
- After a worker has resolved a conflict, the merge is pushed only if every commit of yours it brought in is on `origin`. Otherwise the work is not pushed.
- `hq` does not push work that changes a hidden file or anything in a hidden directory, such as `.github/workflows/`, until you tap Accept. A pushed workflow runs on GitHub at once with the repository's secrets, so that work comes to you first, because it is not a kind of file that merges without you.
- On GitHub, accepted work reaches your checkout only when you pull. `hq` leaves the checkout as it is.

### Conflicts GitHub tells hq of

Finished work can wait on a card while other work merges into your branch. A GitHub webhook tells `hq` each time a branch moves, so work that now conflicts goes back to its worker at once, not at your Accept.

1. On GitHub, open the repository's Settings, then Webhooks, and add one. The payload URL is `hq`'s address with `/github` after it, such as `https://hq.example.ts.net/github`. The content type is `application/json`. The secret is what `~/.hq/github` holds. Pick "Just the push event".
2. GitHub must reach that address from the internet, for example through Tailscale Funnel or a proxy. Let only `POST /github` through: it is the one address that needs no pairing.

On each push to a branch, `hq` looks at every task on that repository whose finished work waits on a `review` card and whose pull request goes into that branch. For each one it fetches `origin` and the worker's commit, and merges the branch into the work in the repository, with no checkout.

- With no conflict, the work and the card stay as they were.
- With a conflict, it leaves the merge open in the worktree and sends that task's worker the files that clash, as its next turn. The card goes, and the Log page shows the send-back with the cause `conflict`. The resolved work is then tested and judged like any other.
- A delivery whose signature does not match the secret is refused. A signed one can only have `hq` look for a conflict, so a worker that read the secret could do no more than that.
- Work whose worker left files uncommitted, or that was sent back three times in a row since you last replied, is left on its card.

### Who is working

The Workers page first lists the machines that run workers. The machine `hq` runs on comes first, by its host name. With `-temporal`, the machine `-workers` names follows, then each machine a task has named, each with the runners Temporal says are polling its queue, by their Temporal identity, or "no runner". A machine no task has named is not listed: Temporal can say who polls a queue, not which queues exist. If Temporal does not answer within two seconds, the page says so and lists only this machine. Without `-temporal`, the page says that no other machine is reachable.

Then it says how many agents are working, and for each agent its task's number, repository and text, and what it is doing: the file it is reading or editing, or the command it is running, in the agent's own short description of it. The list refreshes itself while an agent works, every four seconds, so the blurbs stay current. The Queue's cards and the Tasks page's open and closed tasks refresh too, as soon as a card arrives or goes or a task is added, ordered or closed. A refresh does not disturb what you are typing: a card or task that is still there keeps its place in the page, and only its top line is renewed.

- A task's number is its place among all tasks by when it was added. It is the number on the task's own entry, and the one the orchestrator uses, so "do #3 first" means that task.
- `hq` takes this from the hook each worker already sends it before every call. Nothing extra is asked of a model.
- An agent that has not called a tool yet in this run shows as "Thinking".

### Budgets

Under Budgets on the Workers page, give each repository that has had a task a share of your weekly limit, in percent, and tap Save. Leave a box empty for no cap. Only that form sets a share; the orchestrator cannot.

- `hq` reads your weekly limit from what Claude Code prints as each worker runs: how much of the week is used, and when it resets. A repository's use is how far the weekly limit moved while its workers ran. It starts again from zero each week.
- A point is one percent of the weekly limit. Each worker run in a repository with a share has what is left of it as its cap, in dollars at what a point has cost so far, and Claude Code stops the run there. Until a run has said how much of the week it used, no run has a cap.
- When a repository has used its share, its tasks wait for the week to reset, and the Tasks page marks them "starts Nov 23 09:00". No card comes. Raise the share and they start at once.
- When a usage limit refuses a worker's turn, the 5-hour one or the weekly one, the task waits for that limit to reset, then runs the same turn again, as Retry does. A task added meanwhile is read by the orchestrator once the limit resets. No card comes for either.
- A share is a percent above 0 and up to 100. The shares can add up to 100% at most.
- The page names a repository on GitHub by its owner and name, such as `acme/greet`, here and on every card and page. Any other is named by its folder.

### Cards

A `decision` or `review` card starts with "In short:", two sentences that say what you are asked to decide and what each answer leads to. A Claude turn with no tools writes them. It reads what you wrote, the card's text and its options. For a review it also reads the worker's diff, unless the diff is over 100 KB. If that turn fails, the card shows without a summary.

Each card below has one line for each fact, so a new fact is a new line at the end of its card.

#### `question`

- When: before the worker of a task from the Tasks page first starts, the task leaves a choice open that your words do not settle.
- A Claude turn with no tools reads the task, its repository and your principles.
- Your answers: one of its options, or your own text.
- It is added to the task's text under "hq asked:" and "You answered:", which the worker starts from and the judge reads.
- Once every `question` card of the task is answered, the orchestrator reads the task again, and may ask again.
- The turn lists every choice the task leaves open that changes what gets built, a part of what you asked that would be left out included.
- Each question is a card of its own, and all of a task's cards come at once. Answer them in any order.
- The card's text gives the question with the answer the orchestrator recommends, which is the first of its options.
- An answer is added to the task's text as you give it. If `hq` restarts while some of the cards are open, the task is read again with those answers and only what is still open is asked.
- A choice your own words settle is not asked. The turn must quote those words, from a principle or the task, and `hq` checks the quote as it does for a worker's question.
- The orchestrator's answer to such a choice is on the Log page, marked `orchestrator`, with your words it quoted. The worker starts with it. It is not added to the task's text, and the judge does not read it.
- Each read replaces the answers the read before it gave, so the worker is not told an answer your reply has changed.
- A task that leaves nothing open gets no card.

#### `decision`

- When: the worker needs a call the orchestrator could not make for you.
- Pictures and videos the worker saved in its worktree and listed in its result show on the card, and a video plays there.
- Your answers: one of its options, or your own text. The worker carries on with it.
- Your answer is added to the task's text under "Your answer to the worker's question:". The judge reads it as your own words, even for a task the orchestrator worded.
- The orchestrator then writes the task's checklist again from your words with the answer in them, and the worker is given the new list with your answer.
- A worker's rules tell it to ask this way, and to leave the test as it is, when the task cannot be done as asked or a test looks wrong.

#### `review`

- When: the worker says it is finished and the orchestrator did not merge it.
- The card shows the report, why it was not merged, and the files that would land once `hq` could list them.
- Your answers: Accept merges the work and closes the task.
- When the orchestrator left the work to you, Retry has it run its checks again, the judge and the pull request's checks, with no turn of the worker's: use it once you have fixed what stopped it, such as a token or a missing tool.
- Any other text goes back to the worker as feedback, and is added to the task's text under "Changes you asked for:".
- The judge reads it as your own words, even for a task the orchestrator worded, so reworked work that does what you and the task asked can merge without you.

#### `permission`

- When: auto mode blocked a call a worker made, or Claude Code asks before running it.
- Your answers: Allow lets the worker run that call once. Deny leaves it blocked, and the worker carries on without it.

#### `failure`

- When: the run did not produce a usable result.
- When: the orchestrator could not read a new task.
- When: a worker's run was stopped at its repository's share, and `hq` could not read when the week ends.
- The card shows which, and any task the orchestrator added to put it right.
- Your answers: Retry runs the failed turn again, with the answer it carried. Your own text is sent instead.
- A `claude` that was killed (`exit status 143`) is run again first, three times in all and two seconds apart.
- So is a worker whose session was lost and whose fresh session failed. The card comes only then, and says how many were tried.
- When: the worker's run reached 1000 turns, the most `hq` gives one run. Retry runs the same turn again in the same session.
- When: a worker on `hq`'s machine, or on the workers' runner, held its slot and made no call for the time `-quiet` sets, while no card of its task was open. The card names its last call.
- On that card, Retry stops the worker and runs the same turn again. Your own text stops it too, and is sent in place of that turn. The card goes by itself when the worker makes a call or its turn ends. `hq` never stops a worker without your tap.

### Review of hq's own work

Every hour, once a task has closed since its last review, the orchestrator reviews the latest closed tasks. Set how often with `-evaluate`, such as `-evaluate 12h`; `-evaluate 0` turns it off. The schedule runs from the last review that ran, so a restart neither skips one nor runs one early. With no task closed since, nothing runs.

To run one now, tap Review hq's work now on the Log page. It is the same review over the same tasks, and it runs with `-evaluate 0` too. The page says at once that it started; its entry shows in the log a few minutes later. With no task closed since the last review, it says so and runs nothing. A tap while a review runs, from the schedule or another tap, starts no second one.

Once the review has started, a green line at the top of the Log page says so. A tap while another review runs says that one is running. A review that cannot start, such as with no task closed, shows why in a red toast. A review that fails once started is logged with the cause `tools`.

The review is a Claude turn with no tools. It is shown the rules `hq` gives its agents and their version, the repositories tasks have used, the number it steers by, its last report, the tasks it made before and how each stands, and the 50 latest closed tasks, with those closed since its last review marked. For each closed task it is shown how it closed, its checklist, what it took, the merge it put right or the later task that put it right, and each time `hq` sent its work back or put it to you, with why. Text from workers and tools is handed over between two marker lines made for that turn.

It writes what it found on the Log page, as an `evaluation` entry, and adds up to three tasks, each to fix a cause seen in two tasks or more: a project's CLAUDE.md, tests or tooling, or the rules `hq` gives its agents, which are in `hq`'s own source. Each is a task at once, with no card and no tap, and its worker starts. Only a directory a task has used gets one.

- A review that fails is logged with the cause `tools`, and its tasks are reviewed the next time.
- It does not propose a change to your principles. It can say in its report that one would help.
- The number the review steers by is the cards you answered for each merge that needed no fix. Lower is better. The Log page shows it above the button, a line for each of the last four weeks in which a task closed, by when the task closed.
- A card counts when you answered it for a task that has since closed. The line also says how many you answered with only Accept, Allow or Retry: cards `hq` might have settled itself.
- A merge needed a fix when a later task names it as the work it puts right, unless that task was canceled. The line says how many did, and how many of those the orchestrator had merged without you.
- A task the review made counts as no merge, so the review cannot better its number with its own work. Cards you answered for such a task do count.
- No more than three of the review's own tasks are open at once. A review that runs while three are open adds none, and with two open it adds one.
- The Tasks page marks each of them `added by hq's review`. Cancel one there if you do not want it: the next review is told you canceled it.
- Such a task's work merges like any other: by the rule in code, a judge and the pull request's checks. The judge is told you did not write the task, and holds the diff to the task's own text.
- The judge's rules call such a change risky, which brings it to you on a `review` card, when it removes or loosens anything work must pass before it merges, such as a test, a check, a rule in code or what a judge is told to refuse. They do the same when it changes who may approve, add or cancel anything, lets an agent do what it was kept from, such as running a command, pushing, deploying or deciding what it was to ask you, or adds to what a project does for its users. A change to build, CI or deploy files comes to you as for any task.
- A question from such a task's worker is answered for you only from your principles or your own answers on its cards, never from the task's text, which you did not write.
- When one of `hq`'s own tools stops such a task, `hq` adds no task to unblock it. It is your card.
- Each task the review adds says what should stop recurring once it is done, with the count the review saw. The review's entry on the Log page shows it, and the task's file keeps it as `stops`. The task's text does not carry it.
- The next review is shown it beside each task it made, with whether the task is open or how it closed, and says in its report whether what it was to stop has stopped. Its rules prefer a fix a machine checks, such as a new test or lint rule, to a line of text, and let a task take out a line of a CLAUDE.md or of `hq`'s rules that did not help, one its own task added included.
- A proposal the review made before it added tasks itself, which you had not answered, gets no card and no task. It is at the end of the Log page.
- Short of what the judge's rules call risky, a change such a task makes to a CLAUDE.md, or to the rules `hq` gives its agents, merges without you when the judge finds that a mistake in it would be cheap to notice and to undo. The same holds for a task you asked for.
- The rule in code holds for such a task as for any other. A hidden file such as `.golangci.yml` or a CI workflow, a link, a program, a principle, and work with no Actions run that passed still come to you.

### A question from another agent

An agent that is not one of `hq`'s workers can ask you a question: a Claude session you run yourself, or a script on another machine. It needs the address of `hq` and the token in `~/.hq/token`.

```sh
curl -sS -H "Authorization: Bearer $(cat ~/.hq/token)" \
  -d '{"id":"1","question":"Move the media stack to lime?","options":["Move it","Leave it"]}' \
  https://hq.example/ask
```

The question shows as a `decision` card under the name "outside", with a push. Its first line says an agent that is not a worker asks it, and that `hq` cannot check who. So the agent should say who it is in the question. The call waits, and prints your answer once you give it: the option you tapped, or your own text. `options` may be left out.

If the call is cut off, or `hq` restarts, send the very same body again. While the card is open that joins it. After you have answered, it prints the answer at once. A reply of 503 means not answered yet. A new question needs a new `id`, or a body that differs in any way.

The orchestrator never answers these, and no summary is written for them.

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

The card says that an agent added the task and that `hq` cannot check which agent, so the agent should say who it is in the text. The card is in the log once answered. A task that waits for you stays waiting across a restart, and its card comes back. An agent cannot cancel a task, and sending the same form again adds nothing.

At most five tasks from agents wait for your approval at once. A sixth is refused, with a reply of 400, until you answer one.

### Tasks over MCP

An agent can also read and add tasks through the Model Context Protocol, at `/mcp` on `hq`'s address, with the same token. For Claude Code:

```sh
claude mcp add --transport http hq https://hq.example/mcp --header "Authorization: Bearer $(cat ~/.hq/token)"
```

It offers two tools:

- `list_tasks` lists the open tasks: each one's id, repository, folder, state and text, and the folders a new task can name.
- `add_task` takes an `id` of the agent's own, a UUID, the task's `text` and the repository's `dir`, its full path on `hq`'s machine. The task waits for your approval on a card, as one posted to `/tasks` does. Sending the same call again adds nothing.

No tool answers a card or approves a task: only a paired device does. The server keeps no session and sends no stream, so `GET /mcp` is refused.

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
- n adds a task: what you want, then its repository. The box starts on the first repository the Tasks page offers, and Tab completes another from that list. It takes a full path or `owner/name` on GitHub, as the Tasks page does.
- Page Up and Page Down scroll a long card. r reloads. q quits.

A card's pictures and videos are not shown in the terminal: it says how many there are, and the Queue page shows them. A task added here cannot name a machine. A link to review on GitHub is shown as text.

### Merging

A merge, yours or the orchestrator's, has the same steps:

1. `hq` fetches the worker's commit from its worktree into the repository, as the branch `hq/<task id>`. For GitHub, it fetches `origin` and merges `origin`'s copy of the checked-out branch into the work. For another `origin`, it fetches the checked-out branch, fast-forwards your checkout to it, and merges the checkout's branch into the work. With no `origin`, it merges the checkout's branch. Each merge is made in the repository with `git merge-tree`, so no checkout changes and no branch moves.
2. It lists the files that differ. The orchestrator then runs the judge on exactly that commit. `hq` runs no tests itself: each project's CI says how its tests run.
3. For GitHub, it waits for each GitHub Actions run on the worker's commit with `gh run watch`, then merges the pull request with `gh pr merge --merge`, naming the commit the runs were on. A run that fails goes back to the worker with the end of its failed steps' log, up to the first error, unless the latest run of the same workflow on the commit of your branch that `hq` merged in failed too. Then the work is your card, with cause `checks` and the same log, and Retry runs the checks again. A run `hq` cannot read is your card, with what `gh` said. The card blames the token only when GitHub refused it. While `hq` waits for the runs, a GitHub it cannot reach is asked again until it answers or the 30 minutes are up. When the work was pushed only at the Accept, or the orchestrator accepts it, `hq` first waits for GitHub to start those runs, if the repository has workflows. On your Accept, a repository with no workflows is merged at once. The orchestrator merges only once a run has passed: a run that was skipped or neutral tested nothing. Checks from anything but Actions are not waited for; a branch rule that requires them still holds the merge. GitHub's merge of the pull request is what lands, not the commit `hq` tested; CI on the branch then runs on that.
4. For another `origin`, it pushes the tested commit to the branch on `origin`, as a step on from what `origin` holds and never forced, then fast-forwards your checkout to it.
5. Just before the merge in step 3, `hq` asks `origin` for the repository's branch again, and in step 4 it looks again when the push or the fast-forward is refused. If the branch moved since step 1, as when another task merged, the steps run again at once, with no card and no worker turn: the branch is merged in anew, and the rules and the judge check the new merge. The judge is not asked again when the diff it reads is the same, byte for byte. On GitHub that merge is pushed to the pull request, `hq` waits for its runs to start and pass, and the merge names it. After three passes that each found the branch moved, the work is your card, with cause `moved`. A fast-forward of your checkout refused after the push reached `origin` is your card as before.
6. A failed run sent back to the worker, or shown on your card, also names the job and step its log ends in, such as `job "test", step "go test"`.
7. When `gh` cannot read a failed run's log, the worker is told so, with what `gh` said, in place of the log.
8. Work sent back to its worker, for failed checks, the judge, a conflict or files left uncommitted, also carries a few lines of advice on how to find and put right that kind of fault, such as reading a failed log from its first error and running the same command in the worktree. The Log page shows only why it was sent back.

When one of `hq`'s own tools stops the orchestrator's merge, the orchestrator may add a task to put it right. That happens when git cannot read the repository's branch, the judge does not answer, or GitHub will not show the pull request's checks. The orchestrator is shown your words for the work and what the tool said, and picks a repository an earlier task has used. The new task goes first in the order, is never held, and is marked "to unblock #1" on the Tasks page. The blocked work's card says what was added. Once that task merges, the orchestrator checks the blocked work again by itself. If the task is canceled, the card stays for you. The judge reads the new task against what you wrote for the work it unblocks, and it merges under the same rules as any other task, so a change to a `Dockerfile`, CI or deploy file still comes to you. A merge GitHub refuses, a failed test, a judge's refusal and a conflict never get such a task. Each blocked work gets one at most, and a task made this way gets none of its own.

A worker's turn that fails because git or `claude` exited with an error is treated the same way. The orchestrator is shown your words and what the program said, and may add one task to put it right. Its `failure` card says what was added. Once that task merges, `hq` runs the worker's turn again, as Retry does. A run stopped at its share, and a turn that ran but gave no usable result, never get such a task.

A worker's run stopped at its turn limit never gets such a task either.

For a repository not on GitHub, the work lands in your checkout alone, with no push, when there is no `origin`, when `origin` cannot be read, or when your checkout holds commits `origin` does not have. Those commits are yours to publish. If `origin` refuses the push, nothing lands in the checkout either, and you get a card that says why.

What protects your checkout:

- `hq` runs one command there, `git merge --ff-only --no-overwrite-ignore`. Git refuses it when it would overwrite an uncommitted change or an ignored file of yours.
- Nothing lands if the repository is on no branch, as in the middle of a rebase, or if its branch or commit changed while the work was checked.
- Your Accept is for the list of files on the card. If the list has changed since, for example because you switched branches, you get a new card with the new list first.
- For GitHub the repository's branch changes only through the pull request's merge, which GitHub's own branch rules can refuse. For another `origin`, `hq` pushes the branch only as the last step of a merge. Before that the only pushes are to `hq/<task id>`: the worker's commits, and on GitHub `hq`'s merge of the repository's branch into them when that branch moved during a merge.

If a step fails, the next card shows git's message, and the task's branch is put back to the worker's own commits.

A conflict in step 1 is the one exception. `hq` leaves the merge open in the worktree and names the files. The worker resolves them and commits, which ends the merge, and the steps start again.

- Whether the orchestrator or your Accept finds the conflict, the worker gets it as its next turn, with no card. It is on the Log page as a send-back.
- The task's branch then holds a merge of your branch. The files listed, the diff the judge reads and the GitHub link all start from the commit of yours that was merged in, so they show the worker's change alone.
- On GitHub, a push to your branch while the work waits on its card is checked for a conflict too, through the webhook in [Conflicts GitHub tells hq of](#conflicts-github-tells-hq-of).

### Order

`hq` puts no cap on how many workers run at once: every open task that waits on nothing has its worker, so the only limits are the machine's and the Claude account's. The orchestrator's order is the order of the Tasks page and of workers' cards on the Queue, and of the tasks it holds back in one repository. The orchestrator sets the order again whenever you send it a message and whenever a task is added from the form while another is open; say what is urgent, or state it as a principle.

The orchestrator also holds back a task whose work would change the same code as a task ahead of it in the same repository. A held task gets no worker until every open task ahead of it there has closed, so it starts from their merged work and its merge does not clash with theirs. The Tasks page marks it "waiting for #3 to close". A new task in a repository that already has an open task is held until the orchestrator answers; if its turn fails, the task stays held. A task held behind none in its own repository runs at once.

Tell the orchestrator when a task is to begin, such as "run the upgrade tonight at 2am", and it gives the task a start time. Until then the task gets no worker, and the Tasks page marks it "starts Nov 17 02:00". At that time its worker starts. The start time is kept in the task's file, so it holds across a restart. A start time in the past starts at once. The orchestrator works the time out from the time on the machine `hq` runs on, so name your time zone if it is not that machine's. A start it gives that is not a time with its offset adds no task, and its reply says so.

Cancel on the Tasks page stops the worker and closes the task.

The Chat page sends a message to the orchestrator: a Claude turn with no tools that sees your principles, the task list and the last ten exchanges. The page shows those exchanges above the box. Clear the conversation, above them, leaves every exchange up to the latest one shown out of the page and out of the orchestrator's prompt. Their files stay in `<store>/chat/`, so a principle stated in them is still kept and used, and `<store>/cleared` holds the time it cleared up to. It answers, it can add tasks, which start at once, and it can reorder them. When a message is unclear, or a task would need a guess to word, it adds no task and asks you what you mean. It can only add a task in a repository an earlier task has already used, so the first task for a repository goes through the form. It cannot cancel a task or change its text.

## How it works

`POST /hook` takes only what a task's worker sends while it holds a worker slot. An event from any other session, one you run yourself or a task's session resumed by hand after the task closed, gets an empty reply and raises nothing, so Claude Code goes on as if `hq` were not there. Such a session raises a card only by asking outright, through `POST /ask`.

A worker's card exists only while `hq` runs. An ask becomes a file in `<store>/asks/` when you answer it from the phone, or when the orchestrator settles it for you: YAML frontmatter (`id`, `kind`, `session`, `dir`, `created`, `answered`, `by`, `answer`, and `cause` when there is one) followed by what was asked. The Log page lists those files, newest answer first, 25 to a page, with links to older and newer entries. Each entry shows the answer and the start of what was asked, one line each. Tap an entry to read all of it. The search box keeps the entries that hold every word you type, in what was asked, the answer, the folder, the kind, who answered or the cause. Letter case does not matter.

An entry for work `hq` sent back or left to you, and for a failure, names its cause, which the list below the search box filters by:

| Cause | What stopped the work |
|---|---|
| `uncommitted` | The worker left files uncommitted. |
| `conflict` | Your branch changed the same lines, or does not merge into the work. |
| `moved` | Your repository is on no branch, or moved while the work was checked, or what would land changed since the card. |
| `rule` | The rule in code keeps it for you: a link, a program, a hidden file or principles, no Actions workflow or no run that passed, another machine, a diff too large, or nothing committed. |
| `judge` | The judge did not pass it. |
| `tools` | One of `hq`'s own tools failed, such as git, the judge's turn, the turn that reads a new task, or GitHub's checks. |
| `push` | The work could not be pushed. |
| `checks` | The pull request's checks failed or did not finish. |
| `refused` | GitHub or `origin` refused the merge. |
| `budget` | A worker's run was stopped at its repository's share, and `hq` could not read when the week ends. |
| `failed` | The worker's run gave no usable result. |
| `quiet` | The worker made no call for the time `-quiet` sets. |

Queue order: cards follow the orchestrator's order of their tasks whatever their kind, so the first-ranked task's card leads.

The device cookie opens the pages and answers cards. The token can only raise cards, add tasks that wait for your approval and list the open tasks. A worker can read the token, so it must not be able to approve its own prompt.

The reply to a `PermissionRequest` decides whether a tool runs, so a worker's hook takes the address, the token and the key from `~/.hq/`, not from variables of its own, and it ignores proxy variables and `~/.curlrc`. That keeps a stray `http_proxy` from sending approvals somewhere else. It is not a defence against a hostile environment: whatever can set `HOME` or `PATH` for a hook already runs its own code.

A page that answers, subscribes or opens pairing must be `hq`'s own. The cookie alone is not enough: another page on a sibling port or host of the same site sends it too, so `hq` refuses any post the browser does not mark same-origin, and no page may frame it.

A permission card shows the whole tool input: a shell command first, then every other field.

A task is a file in `<store>/tasks/`, in the same format as an ask. Its id is also its worker's Claude session id, so a worker is resumed by task id alone. Open means it has no `answered` time; closing writes `answer: Accept` or `answer: cancel`, and `by: device` or `by: orchestrator`. Each turn of a worker is one `claude -p --restricted` run that returns a typed result; the orchestrator settles that result or `hq` turns it into a card. A message to the orchestrator is a file in `<store>/chat/`, of kind `chat` or `principle`.

Only a paired device can add or cancel a task or message the orchestrator. A session cannot answer a worker's card, and cannot ask in a worker's name: a worker's prompt carries a key that `hq` makes at each start and gives only to its own workers. A session on another machine holds the token and not that key. The key is in `~/.hq/worker`, which only you can read, and never on a command line. A process running as you on the same machine can read that file, as it can read everything else of yours. The chat turn's prompt holds your messages, its own replies and the task list, and never a worker's report, so a worker cannot ask it for more tasks or plant a principle. A worker's question does reach the turn that answers it, which can only pick one of the worker's own options. The judge reads the task, its checklist and the diff, and on a second look its own earlier reason and what changed since, so an answer the orchestrator gave cannot widen what merges. The checklist is written from the task's text, beside a list of the tasks whose work merged in its repository, which its rules call data. The review of `hq`'s work does read workers' text, between marker lines, and what it writes becomes a task with no tap. The chat turn, the checklist turn and the judge are told such a task is not your words, and the orchestrator never quotes its text as yours.

Over the tailnet, a device of `hq`'s own Tailscale user counts as paired. Tailscale, not a header, says whose it is, so a request to `hq`'s own port cannot claim it. A process that reaches `hq` through the tailnet from a machine signed in as you counts as you, as any of your devices does. Tag a machine that runs workers, a runner or other people's code, so that it is not you on the tailnet.

A container counts too. A pod's traffic to the tailnet usually leaves through its node's own Tailscale, so a workers' pod on an untagged node of yours reaches `hq` as you. Tag the node, or keep the pod off the tailnet, for example with a NetworkPolicy that blocks `100.64.0.0/10`.

A worker runs as you. `--restricted` keeps its file edits inside the worktree and limits what it may run, which guards against slips, not attacks: a worker's own `go test` runs code it wrote, `make` runs whatever a Makefile the worker can edit says, and read-only shell commands can read any file you can. Its commits carry the machine's git identity.

The pages send their forms with `fetch`. When `hq` refuses one, or cannot be reached, its reason shows in a red toast above the tabs and the page stays as it was. A tap on the toast closes it. When `hq` accepts one, the page it sends back is shown as it is, so it loads once. Without JavaScript, a form posts as plain HTML and an error is a bare text page.

Each worktree is a clone made with `git clone --no-local`, so it shares no git folder and no object file with the repository. `hq` runs its own git in the repository only, and reads a worker's commit by fetching it from the worktree, which runs none of the hooks or settings a worker can put in the worktree's git folder. git runs inside a worktree only where its worker runs: to make it, to see whether the worker left files uncommitted, and to leave a conflict open. With `-workers`, that is the workers' container, so nothing a worker writes in its worktree runs in `hq`'s.

## Limits

- Without `-temporal`, cards do not survive an `hq` restart. Each open task's worker is run once more to give its result again, and the orchestrator settles that result again: one worker turn per open task, plus a test run and a judge turn, or an answer turn, and a push for what it leaves to you. The count of send-backs starts again too, so a task that fails its tests can take three more turns before you see it.
- The orchestrator's order and the tasks it holds are not stored. After a restart the oldest task leads and none is held until your next message or task.
- The orchestrator orders tasks, not single cards: a task's card takes the task's place.
- `hq` pushes a worker's commits before the tests and the judge, since the push is how you get to read them. On a public repository the branch is public at once, and whatever CI the repository already runs on a push runs the worker's code. Only a change to a hidden file or directory holds the push back.
- `hq/<task id>` branches on GitHub are never deleted. A pull request you merge on GitHub yourself is not seen by `hq`: the task stays open until you tap Accept, which finds it merged and closes the task, or cancel it.
- Every repository with an `origin` gets these pushes, a shared one included, and its branch gets each merge.
- A repository not on GitHub whose branch takes changes only through a pull request refuses the push. `hq` opens pull requests only on GitHub, so work there waits on a card until you merge the `hq/<task id>` branch yourself.
- On GitHub, a branch rule that requires an approving review blocks every merge `hq` makes: its pull requests are opened with your token, so they are yours, and GitHub does not let you approve your own. Require the pull request and its checks, not a review.
- If `hq` stops in the instant between the push and the task being closed, the task comes back with a card that says the worker committed nothing. Accept, twice, closes it.
- The link on a card is made from `origin`'s fetch address, and only for an address that is plainly GitHub's. If the remote has a separate push address, the link may not be where the branch went.
- After a push that failed, the worker's next report pushes again. On GitHub, Accept does too. Elsewhere, Accept merges into your checkout.
- Orchestrator turns over the task list run one at a time, so a message sent while tasks are being put in order waits for that turn.
- Work sent back to the worker has already been pushed to its branch.
- `hq` hears of a push only from GitHub's webhook, and acts only on the `push` event. A delivery GitHub could not make, as when `hq` was down, is not made again, and the conflict is found at the next push or at Accept.
- A restart judges every finished task again, so work that waited for your tap may be merged by the orchestrator instead.
- A principle is used to answer workers' questions and to order tasks. The judge does not read principles, so "always ask me before touching sign-in" does not stop a merge.
- A worker can read `<store>/chat/`, so it can word a question to fit a principle. It still gets only one of its own options back.
- Work is merged into whatever branch is checked out in the repository at that moment, which may not be the branch the task started from. The card's file list is made against that branch.
- A task made to unblock work fixes the repository, not the `hq` that is running or the machine. A fix to `hq` itself takes effect only once it is deployed, so the blocked work may stop the same way again and come to you. A login that ran out or a full disk has no task that puts it right, so the orchestrator adds none and the card is yours.
- A task to unblock work is made only for work on `hq`'s own machine.
- Only a failed worker's turn or a stopped merge gets such a task. A failed push, a push notification that does not send, or Temporal being down does not.
- Which tasks would change the same code is the orchestrator's guess from their text. Two it lets run side by side can still clash, and the second to finish resolves the conflict.
- A worker that resolves a conflict can still be sent back for a failing test your branch brought in, when that test passes on your branch alone, since its resolution may be the cause.
- A merge left open stays open if you reply about something else or `hq` restarts. The worker's next report is sent back for the unresolved files.
- Two tasks in one repository that finish at the same moment: the second runs its merge steps again on top of the first, three passes at most, then comes to you as a card.
- A merge commit `hq` makes carries the machine's git identity and signing settings. A git step that takes longer than two minutes, such as one waiting for a passphrase or on a slow hook, is stopped and reported on the card.
- A cancel that arrives while a merge is under way loses: the work lands and the task is recorded as accepted.
- Two workers in one repository are each given the whole of what is left, so a project can overshoot its budget by that much.
- Claude Code checks a run's cap between steps, so a run ends one step past it. In a real run a $0.03 cap ended at $0.06.
- A repository's use is how far the weekly limit moved while its worker ran. Anything else that ran then counts too: your own sessions, the other worker, the orchestrator's turns. A run's first request is not counted, and the figures come in whole percents, so a short run can count as nothing.
- A summary is a model's reading of the worker's text and diff, which a worker can word to mislead it. The card shows the worker's report and the files below it.
- A budget belongs to a path as typed. The same repository reached through a symlink or a subdirectory is another project with no budget.
- After a restart without `-temporal`, a task whose repository has used its share waits for the week to reset with no card, even one that had a card: rebuilding a card takes a worker turn.
- A worker session that is lost and started again counts from zero, so the task shows the larger of the two totals.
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
- `hq` runs no tests itself. Work merges without your tap only on GitHub, once the pull request's Actions checks have started and at least one run has passed. Checks from anything but Actions do not count, and a repository elsewhere always comes to you. A workflow that never runs on a pull request leaves the work to you after 30 minutes.
- A file the worker leaves uncommitted stops the merge. A file git ignores does not: it is never pushed, so CI never reads it.
- A `decision` card shows a worker's pictures and videos only for a task on `hq`'s own machine, or on the runner that shares its disk: a worktree on another machine is not there to read. It shows PNG, JPEG, GIF, WebP, AVIF, MP4, WebM, QuickTime and Ogg video files, and no SVG, which can carry script. The files are read from the worktree while the card is open, so the log keeps only the question, and a question from another agent through `/ask` shows none.
- A worker's turn has no time limit. One that makes no call for 30 minutes gets a card, and keeps its slot until you tap Retry or cancel its task. A worker on another machine gets no such card.
- If `hq` is killed with SIGKILL outside systemd, its workers keep running. Stop them before the next start, or two workers share one worktree. Ctrl-C, SIGTERM and a closed terminal stop them.
- An answer tapped in the second `hq` takes to stop can be logged without reaching the worker, which then asks again after the restart.
- `hq/<task id>` branches are never removed, merged ones included, and neither is the worktree of a cancelled task. Remove them with `rm -r` on the worktree and `git branch -d` in the repository. Until then the branch is the record of what a merge brought in.
- A message to the orchestrator holds its request open for the whole turn, a few seconds. A turn cut short by an `hq` restart leaves the message with no reply.
- A file placed in `<store>/tasks/` by anything running as you starts a worker at the next `hq` start, the same way a line added to `~/.hq/device` pairs a device.
- A card on the Principles page does not say which of the two places its file is in. `git status` in the checkout shows what a commit would carry.
- The Queue's cards, the Workers page's list and the Tasks page's open and closed tasks refresh themselves. `hq` keeps a stream open at `/events` for each page, and sends a line when a card arrives or goes, when a task is added, ordered or closed, and every four seconds while an agent works. A page out of view skips those lines and refreshes as it comes back into view. A stream that drops is opened again by the browser, and the page refreshes then. The chat, the budgets, the Log and the Principles show what was true when the page loaded.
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
- The time a card waited counts from when it was last shown: a restart shows it anew, and the time before is lost.
- The rules version is a digest of the rules' text, not `hq`'s commit. A change to the Go rules of a merge does not change it.
- The review sees at most the 50 latest closed tasks and the 20 latest tasks it made, and the first 300 characters of each entry's text. Its tasks are a model's reading of that history, and so is the next review's word on whether a fix helped: the tasks differ, so a count before and after is no experiment.
- A task the review adds says what to change and why, in one text.
- The review's turn counts against no budget, like the orchestrator's other turns.
- The cap is in dollars, at what a point has cost over the tasks measured. It is as rough as that figure.
- Shares and the cap rely on the usage of each window in Claude Code's stream, which Claude Code marks as internal. If a later version drops it, no share binds and no run has a cap, and nothing says so.
- The orchestrator's other turns, the chat, the order, the checklist, the judge, the summaries, the essay and the review, still fail at a usage limit as before. A checklist turn refused there leaves the task without a checklist.
- The Workers page shows each share, not how much of it is used. Each task's file in `<store>/tasks/` holds what its worker used this week.
- Budgets set in dollars before shares are not read. Give each repository a share again.
- A check that fails on your branch too comes to you even when the work broke it as well. `hq` compares the latest run of each workflow, not the tests inside it, and a run on your branch that is still going counts as none.
- A worker has no GitHub token in its environment, so its own `gh` cannot read an issue or a run with it, and a build that fetches private modules with that token fails. A `gh` login kept on disk still works for it.
- The one rule that asks, `Bash(gh pr merge *)`, matches the command as written. A merge written another way, such as `gh -R owner/name pr merge` or through `gh api`, does not ask, and is auto mode's call.
- The sign-in can end up to three days before the date the Queue page shows. Only runs on `hq`'s own machine are read: a runner's machine has a sign-in of its own, and nothing warns before it ends. A restart can send the push for a date again. Claude Code before 2.1.318 gives no date, and then nothing shows.
- Checks that ran against an older state of the repository's branch, because the work waited on a card for hours, are not seen: `hq` cannot tell which state of the branch a run was made against. The branch is read again only for moves while the merge steps run.
- A short gap remains between the last read of the repository's branch and GitHub's merge. A merge that lands in it is not checked with the work.
- On a second look the judge holds to what changed since it last turned the work down. Something it missed before, in lines the worker has not changed since, stays missed. CI and the rules in code still hold.
- A task that was open while the rules changed counts under the version it was added with, though its judge may have run under the next one.
- A worker's run is stopped at 1000 turns, whatever it was doing.
- `hq` hears when a call starts, not when it ends. Claude Code stops a command at 10 minutes unless its settings allow longer, so at 30 minutes a single command does not raise the card. A `-quiet` shorter than the longest command a worker may run raises it for a command that is still running. The card names that call.
- A turn waiting for the workers' container to come back gets the card too. Retry then waits again.
- A device keeps who Tailscale said it was for as long as its connection stays open. A device you remove from the tailnet keeps a page it has open until that connection closes.
- `hq` on the tailnet uploads its Tailscale logs to Tailscale, as any Tailscale client does.
- Sign-in with Tailscale is tested against Tailscale's own test coordination server only. No real tailnet, phone or Let's Encrypt certificate has been tried.
- The review adds its tasks with no tap. Text a worker wrote can shape a task through the review, and that task's work can merge with no person reading either. What stands in the way is the marker lines around the history, the cap of three open tasks, the rule in code on what merges, the pull request's checks and the judge's rules for such a task.
- Whether a task puts right an earlier merge is the orchestrator's reading of the task's text. It can miss a fix, or name the wrong task. A fix made inside another task, or by hand, is not counted.
- A task whose checklist turn failed names no task it puts right.
- The newest week of the number reads better than it will: its merges have had little time to need a fix. A week's line changes later, when a task puts right a merge from that week.
- The review reads the tasks of every repository, and may word a task in one from what it read in another. On a copy of `hq` that also runs tasks in an employer's repository, that could carry the employer's detail into a task and its pull request elsewhere. Start such a copy with `-evaluate 0`.
- With a review every hour and three of its tasks open at a time, the review can add many tasks in a day. Each task's worker counts against its repository's share. The review's own turn counts against none.
- The review adds a task only on `hq`'s own machine. For a directory that only tasks on another machine have used, its entry on the Log page says the task was not added.
- No real review has yet added a task, and the number has not been read against real work.
- A task the review made can change a CLAUDE.md, or the rules `hq` gives its agents, with no person reading the change. Only the judge's rules for such a task and the pull request's checks stand between text a worker wrote and a line every later worker follows.
- The judge's rules for such a task were tried on five sample diffs with the real `claude`, outside `hq`, and no more than that.
- A task you asked for can change a CLAUDE.md with no card as well, when the judge finds the change does what you asked, adds nothing else and is low risk.
- Each worktree holds a full copy of its repository's history, so each open task takes the disk of a clone.
- `hq` merges with `git merge-tree --write-tree`, which needs git 2.38 or later on `hq`'s machine and on every machine with a runner.
- A worker can point its worktree's git folder at any other repository `hq` can read. `hq` then fetches that repository's history as the work, which goes to review like any other. No code of the worker's runs in `hq` that way.
- The workers' container reaches Temporal, as its runner must, and Temporal takes commands from anyone who reaches it. So a worker there can still forge where a task stands, an Accept of yours included, or run a command on any machine with a runner. Until Temporal checks who calls it, the narrow mounts keep a worker from `hq`'s files, not from that.
- A worker can read the token, so it can list your open tasks through `/mcp` and add up to five that wait for your approval.
- The questions `hq` asked you are in the task's text beside your answers, and the quote check takes that text as your words. So the orchestrator can settle a later choice, or a worker's question, by quoting a question it asked you itself.
- Nothing limits how many `question` cards one task gets. The turn is told to list only the choices that change what gets built.

## Test

```sh
go vet ./... && go test -race ./... && golangci-lint run ./...
```

The tests drive `hq.Run` and its HTTP interface the way a worker's hooks and a phone do. The ones for another machine start Temporal's development server, which the SDK downloads on first use.

On GitHub, each pull request and each push to `main` runs `golangci-lint` with the version the image has. The workflow is `.github/workflows/lint.yml`.
