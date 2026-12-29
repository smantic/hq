# hq: plan and status

Brought up to date on 2026-11-17, at commit `6aa1077`.

`README.md` says how `hq` works today and lists its limits. This file says why `hq` exists, what Tyler decided, what is built, what is not, and what comes next.

Tasks run side by side and each edits this file, so each adds lines rather than rewriting shared ones. The "Brought up to date" line changes only when the whole file is checked again, not for one task. Every other rule is under "PLAN.md and README.md" in `CLAUDE.md`.

## Why

Tyler runs dozens of Claude sessions at once, plus delegated agents. They stall on decisions only he can make, and those decisions reach him in four places: a ticket tracker, a team dashboard, chat and terminal panes. Personal projects and real life have no queue at all. He wants:

1. An orchestrator that triages one task queue across personal coding projects, work and real life, and delegates tasks to agents.
2. A command center, reachable from his phone, showing one priority queue of decisions that need him.
3. Answered decisions kept as a decision log.
4. A second brain in the same command center, with a second agent that files intake into it.
5. The Claude sessions he runs himself linked to that same queue. Dropped on 2026-11-15, by his word.

## Decided by Tyler

These are fixed. Do not reopen them. A new decision is a new line at the end of the list under its date, with a new date line when the day has none yet.

2026-11-13:

- Hosted on his own always-on Linux machine at home. His phone reaches it over Tailscale.
- It must fix four pains: too many places to look, no priority order, slow to answer on a phone, answers leave no record.
- No Linear in the loop: "I dont like the linear workflow". Agents exchange asks and decisions with `hq` directly.
- `hq` is the task list.
- Agents run on his personal Claude subscription through the Claude Code CLI.
- Life items arrive two ways: he captures them, and agents watch personal Gmail and Google Calendar.
- Autonomy: "Agents can only implement functionality that I have asked for. A orchastrator can determine whether it needs to escalate to me, but low risk changes that have a high confidence of meeting the expected functional ask can be merged automonlously."
- "I want to be integrated into claude harnesses as well." Overruled on 2026-11-15, below. The sessions he runs himself, in a terminal, the desktop app and IDE extensions, send their permission prompts, questions and idle waits to the queue, and can use the brain and the log. They must not hand tasks to the orchestrator.
- "I want to be able to view the HQ from my chrome box as well." Any number of devices pair.
- "can we build a chat box on the page to talk to the orchastrator, and i want to maintain a list of tasks that the orchastrator will delegate to ai agents"

2026-11-14:

- "I want the orchastrator to rank tasks, judge work and decide what to escalate."
- "Orchastrator should answer agent's questions if it knows what I would say. ideally it can cite evidence and then log the decision. If it has a doubt it will has to escalte to me. I will espouse my principles to the orchastrator for it to reason answers to for the agents."
- "Sending rejected work back to the worker."
- "it can push, and it is expected that agents will push code to a branch that can be reviewed on github."
- "Unlimted question answering, but the orchastrator needs to have good judgement on whether or not the question needs to be escalated."
- "the orchastrator can re-order tasks or decisions in the decision queue depending on priority"
- "I want to be able to allocate my claude limit to the different projects that are for the delegated tasks. The orchastrator should also be able to stop any agents if it is using an inapropriate amount of context beyond what I had budgeted for the project."
- "I would like to see the number of agents working, what task number they are working on and a very short blurb of what they are currently doing."
- "I want to decide on changes to all of my other projects." He means he wants to use `hq` for all of his projects. It was first read as a wish to approve each change, which was wrong.
- "the agents need to be able to run and test code"
- "The orchastrator should be intelligent enough to allowlist commands depending on the project, and it should know what permissions should be granted to the agent in order to execute my instructions."
- "claude -p runs without an approval surface, but the whole point of this project to provide a unified approval surface for all of my claude projects."
- "Can we have a page with listed principles? Then translate the principles in my claude.md to the principles tab"
- "smantic hq is private. Yes do build the principles folder that can be generic across all work"
- "I would like to be able to edit the principle or delete them on the page. Can you add a pen icon to the cards for editing and a trash icon for deleting"
- "I was thinking the hq binary should have to run inside the repo so it can use the repo as a data store"
- The two instances "should share the decision log and queue, tasks and principles", and "I want the chat principles to be included on the home machine too". The three principles he had stated in chat are now in `COMMANDMENTS.md`.
- "I want to eventually have a single place where i can orchastrate work and personal project tasks, but we dont have to implement tha tyet"
- "I do want notifications to reach the lock screen with information. no concern about privacy". A notification carries a very brief summary of what is asked.
- "I want a single HQ instance to be able to delegate work to multiple different machines. Eventually including my workstation"
- "All of the machines will be on my tailnet, and I would like to use my tailnet as a shim to manage the machines."
- "I only review pull requests, only if the orchastrator decides that it needs escalating". Commits and merges in this repository no longer wait for his word.
- "YES one temporal workflow per task." A worker's turn on another machine runs under the task's id, so a second start joins the first.
- "hq should be able to push and merge to any of my repos". Accepted work now reaches `origin`: through a pull request for GitHub (see below), and as a push to the branch elsewhere. In the cluster `hq` holds a token for all of his repositories; the workers' pod does not.
- "move claude runners to run a pod in the cluster by default when no machine is selected". With `-workers`, a task that names no machine has its worker's turns run on a runner that shares `hq`'s disk, and a deploy of `hq` no longer ends them.
- "I want workstation it get its own runner. So I can delegate tasks to my work machine". An earlier entry here said the work machine keeps its own copy of `hq` so work questions stay on his employer's systems. He did not decide that, and it is removed.
- "I want other agents to be able to create decision requests". An agent that is not a worker asks through `POST /ask` with the token and gets his answer back. Its hooks still raise nothing, so the queue holds only what an agent chose to ask.
- "We need to have the workers pod get updated on a deploy as well". A runner told to stop finishes the turns in hand first, so the workers' pod takes each new image without ending a worker.
- "Lets put the task position in the workflow". With Temporal, a task is one workflow that holds where the task stands, and each step is an activity `hq` carries out. He chose this over keeping the position in the store, which survives the same restarts but gives no timeline of the task in Temporal.
- "Whenever we reference a task we can link to the temporal workflow that task was for". With `-temporal-ui`, the Tasks page links every task, and the Workers page each working agent, to the task's workflow in the Temporal UI.
- Temporal carries the work to each machine: "I agree on the plan to use temporal". He is installing it in a Kubernetes cluster on lime and ripper.
- "I dont want a fixed allow list of commands. In fact what I want is claude code auto mode, where the auto mode needs approval, I can do it in the HQ app." Workers now run in auto mode, and a call it blocks is his card.
- "I do not want to be requested for review for a trivial change that I obviously asked for". Work that could not be pushed for review used to come to him unjudged; the orchestrator now tests, judges and merges it like any other. He also said yes to `.html` pages merging without him when the tests and the judge pass.
- "We should have a principle of dont re-invent the wheel, which the orchastrator should use to decide that is ok to go get the package needed to implement the feature I requested." It is in `COMMANDMENTS.md`.
- "This session is appear in the tasks view but there is nothing here for me to do". "I dont care about idle sessions. if there's no decisions to be made and a session has completed its goal, it should be closed". A session gets an idle card only when its turn ends on a question, and that card has a Dismiss button. Since 2026-11-15 a session gets no card at all.
- "how this should work is that the agents push code to a remote branch that is not main and create a pull request. the orchastrator / judge does 1 of 3 things. It either requests changes, accepts the changes for a low risk change and merges the PR into main. Otherwise it will escalate to me to review." On when to merge: "Wait for checks. Failed checks do not esclate to me, the checks need to pass". For a GitHub repository `hq` now opens a pull request for each finished task and lands accepted work only by merging it, once its checks pass. Work on GitHub that cannot be pushed is no longer merged without a pull request. He gave `hq` a fine-grained token for all of his repositories: "I want the orchastrator to work for all my repos".
- "the judge can decide to change go.mod go.sum, this is way too restrictive." A change to `go.mod` or `go.sum` now merges without him when the tests and the judge pass, and the judge no longer calls every dependency a risk.
- "When I request changes on a task, I would like the task description to be updated to include the requested change". A reply other than Accept on a review card is added to the task's text.

2026-11-15:

- "Sessions that I am running in claude apart from HQ runners should not appear in the decision queue tab." "I just want hq to ignore sessions that arent its workers." `POST /hook` now takes only what a task's worker sends while it holds a slot. Any other session gets an empty reply and no card or push. The plugin, its idle and question cards, and the pushes on Claude Code's `Notification` hook are removed. Workers never needed the plugin: `hq` gives each its own hooks.
- On a card that told him to Accept again because GitHub had not started the checks: "This should not happen. If its not ready for review Dont ask me to approve it." An Accept that pushes the work now waits for its checks to start, then for them to pass.
- On a card whose push failed with "Could not resolve host: github.com": "fix the cannot resolve github issue". A git or `gh` command that cannot reach the host is now run again for about a minute before it makes a card.
- "I want the judge to summarize decision requests or reviews for me". A `decision` or `review` card now starts with a two-sentence summary, written by a turn with no tools that reads the card and, for a review, the diff. The push carries it too. The judge itself still never reads the worker's report, so the summary is a turn of its own.
- A review of the finished tasks found six merges that clashed: tasks in one repository ran side by side from the same commit. Offered one worker slot per repository, he said: "implement orchastrator ordering instead of one slot per repo". The orchestrator now holds back a task whose work would change the same code as one ahead of it in that repository, until that one closes.
- On a merge stopped by hq's own tools: "Orchastrator should be to create a new task, if it means unblocking something that I asked for". When git cannot read the branch, the judge does not answer, or GitHub will not show the checks, the orchestrator may add one task in a repository he has used. The blocked work is checked again once that task merges. A merge GitHub refuses gets no such task: on the work copy that is the employer's review, which The Mandate keeps.
- "If there is an infrastructure failure the orchastrator should triage it and then immediately create worker tasks to fix the issue." 2026-11-16. A worker's turn that fails because git or `claude` exited with an error now goes to the orchestrator, which may add one task to put it right, the same way as a merge hq's tools stopped. Once that task merges, the turn runs again.
- From the same review, "do 1 and 2": a review card the orchestrator left to him has Retry, which runs its checks again with no worker turn, and the image has `golangci-lint`, which workers kept being blocked on.

2026-11-16:

- "The orchastrator should ask me questions if a given task instruction was not clear. It should never assume." When a message in the chat is unclear, or a task would need a guess to word, the orchestrator adds no task and asks him in its reply.
- Asked whether a task typed on the Tasks page should be checked too, he chose: "Also check form tasks: before a worker starts, the orchestrator reads the task and, if it is unclear, holds it and asks you on the Queue". Before such a task's worker first starts, a turn with no tools reads it. One it finds unclear gets a `question` card, and his answer is added to the task's text. Tasks the chat or hq added are not read again: the orchestrator worded them.
- "The orchestrator should be able to schedule tasks". Of a set time, a repeating schedule or both, he chose a set time: "Start at a set time: one start time per task, kept across restarts". A task the chat adds can carry a start time, kept in its file. It gets no worker before then.

2026-11-17:

- "Any of my GitHub repos should be chooseable from the task list". The Tasks page lists his GitHub repositories beside the folders, and `hq` clones the one he picks.
- "Our workflow needs to work with any GitHub repo, and most GitHub repos don't allow force pushing master, every deploy needs to be a pull request." On GitHub, work lands only through its pull request. The one forced push is to the task's own `hq/<task id>` branch.
- "Incorrect is never escalated unless it fails 3 times." Work the judge finds wrong or doing more than was asked goes back to its worker even when it also calls it risky. Only right work that is risky comes to him. The three tries were replaced on 2026-12-20: see that date.
- "I don't care what lanage the code is in, remove allowlist/blocklist by language." The list of file kinds that may merge without him is gone. Links, programs, hidden files and principles still come to him, and the judge weighs build, deploy and `CLAUDE.md` changes.
- "A change I requested changed on should be able to auto merge if the judge deems that the requested changes and original task are satisfied". The judge reads the changes he asked for on a review card as his own words, also for a task the orchestrator worded.
- From a review of the paper "The Last Harness You'll Ever Build" (arXiv 2604.21003), which loops a worker, an evaluator and an agent that improves the worker's harness from the history of its attempts, he took all four suggestions: "I want all of 1,2,3, and 4. I want the evaluator loop to run on a schedule and it can proposal changes as tasks. Even to prompts, but require my approval". Built:
  1. Each send-back, card and failure in the log names its cause, and the Log page filters by it.
  2. Each task keeps its worker's turns, its send-backs, how long its cards waited on him and the version of the rules `hq` gave its agents.
  3. The orchestrator writes a checklist for each task from his words. The worker is given it, and the judge marks each item; one not met sends the work back with that item named.
  4. On a schedule, 24 hours unless `-evaluate` says otherwise, the orchestrator reviews the tasks closed since its last review, logs what recurs and proposes up to three tasks, the rules `hq` gives its agents included. A proposal becomes a task only on his tap, and that task's work always comes to him for review.
- "The chat should have an option to clear the previous conversation". A clear hides every exchange up to the latest shown, from the Chat page and from the orchestrator's prompt. The files stay, so a principle he stated in chat is still kept.
- "We should be able to display videos and picture artifacts in the decision request view." A worker's result may list pictures and videos in its worktree, and its `decision` card shows them, the videos playable.

2026-11-18:

- "build a way to start an evaluator review on demand". The Log page has a button that runs the scheduled review of `hq`'s own work now, on a paired device only. A tap while one runs starts no second.
- On a Retry card for a killed `claude`: "I should not have to manually retry this class of failure". Every `claude` turn hq runs, the orchestrator's read of a task included, is run again when its process is killed, three times in all, two seconds apart. A worker whose session is lost and whose fresh session then fails starts again from the resume, three times in all. Only then is there a card, and it says how many were tried.
- "I want per repo budgets that budget a percentage of my usage limit", then "I am ok with making the budget be the weekly limit, as long as the orchastrator handles scheduling tasks when the 5 hour limit resets". A repository's budget is now a share of his weekly limit, in percent, and renews when the week resets. A worker's turn that a usage limit refuses waits for it to reset and runs again, with no card. This overrules the call that a budget is a standing total that does not renew.
- "The only information I care about is how each project is budgeted in terms of a configurable % of my weekly limit". The Budgets card on the Workers page shows each repository with one box for its share and nothing else.
- "change the repos to be githubname/repo instead of the path based one". A repository whose origin is on GitHub is named by its owner and name on every page and card.

2026-11-20:

- From research into how others run coding agents, which gave thirty possible improvements, he took the first six: "Please have an opus sub agent implant 1-6" (he means implement). Built:
  1. A worker's rules tell it to ask, and leave the test as it is, when the task cannot be done as asked or a test looks wrong. The judge's rules count a test removed, skipped or made to check less, and a line of the repository's branch the diff undoes, as something extra, and a comment that says the code is right as no evidence.
  2. The judge also says whether the diff alone settles its answers. When it cannot tell, the work comes to him on a `review` card and is not sent back to its worker. Its rules no longer say that an unsure false sends the change to him, which stopped being true on 2026-11-17.
  3. A check that fails on the worker's commit and also on the commit of the repository's branch merged into the work does not go back to the worker. It comes to him on a `review` card with cause `checks`.
  4. The settings a worker starts with make a merge of a pull request ask, and tell auto mode to block a push straight to the default branch and a deploy, publish or release. Each is a `permission` card, and his Allow still runs it.
  5. `hq` starts `claude` without `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN`, so a worker cannot read the token from its environment. `git` and `gh` keep it.
  6. When a run of `claude` on `hq`'s machine says its sign-in ends within ten days, the Queue page says so with the date and one push goes out for that date. The home-install steps pin `claude` and turn its updater off, as the `Dockerfile` does.
- "I want workers to be able to push up a pull request, so change #6". Nothing in a worker's settings asks about or blocks a push of the branch its task is on, or a pull request from it. Only `gh pr merge` asks, since merging stays `hq`'s, after its judge and the checks.

2026-11-21:

- From the same research, he took four more: "Have an opus sub agent implement 7, 10, 11, 14". Built:
  - 14: Just before the merge, `hq` reads `origin`'s branch again. If it moved, the merge steps run again at once on top of it, three passes at most, and on GitHub the pull request gets `hq`'s merge of the branch, so its checks run on what would land. Off GitHub, a push or fast-forward refused because the branch moved runs the steps again too.
  - 11: When the judge looks again at work it turned down, it is shown its reason then and what the worker changed since, and its rules tell it to answer no, or mark an item of the checklist not met, only when that reason still holds or the lines changed since are wrong.
  - 7: Each proposal of the review says what should stop recurring once its task is done, with the count the review saw. Its card shows it, the next review is shown it with how the proposal's task stands and says whether it stopped, and the review's rules prefer a fix a machine checks, such as a new test or lint rule, and let a proposal take out a line of a `CLAUDE.md` or of `hq`'s rules that did not help.
  - 10, the Workers page: each agent's last call comes from the hook it sends `hq` before each call, in place of Claude Code's transcripts.
  - 10, the turn cap: a worker's run stops at 1000 turns, and its task gets a `failure` card with Retry.
  - 10, the quiet card: a worker on `hq`'s machine or the workers' runner that makes no call for 30 minutes, with no card of its task open, gets a `failure` card whose Retry stops it and runs the same turn again. `-quiet` sets the time, and the card goes when the worker makes a call.

2026-11-27:

- "Build authentication for hq through tailscale so the code pairing isn't necessary and set up can be done remotely". Asked who should be let in over Tailscale without a pairing code, he chose: "Only my own Tailscale user, on any of my devices". `hq -tailscale <name>` joins the tailnet itself, and lets in every untagged device of the user its machine belongs to. Everyone else still needs a code.
- "Agents should be able to create tasks on my behalf." Asked whether such a task needs his approval first, he chose: "Create it without asking, but wait for my approval before a worker starts it". An agent with the token posts the Tasks page's form to `/tasks`. The task is on the Tasks page at once, and an `approval` card asks him to start it. No worker starts it, and the orchestrator does not read it, until his Approve.
- "Remove the 2 worker limit. I don't have a 5 hour limit. The whole point of this project is let agents work on implementation while they queue decisions for me to make so I can spend my attention effectively. I have a lot of CPU to spend." `hq` no longer caps how many workers run at once: every open task that is not held behind another in its repository or waiting for its start time has its worker. A task whose own turn a usage limit refused still waits for that limit to reset, and holds back no other task.
- "Worktrees should get removed once the task has been complete". Asked what counts as complete, he chose: "When the task is marked done in hq". A task's worktree is removed once hq marks it done with Accept, after its work merged. Its `hq/<task id>` branch stays. A cancelled task, or one still open, keeps its worktree.

2026-11-28:

- Asked in an interview on his principles whether a worker should fix a loose end outside the task, he answered: "Remove the claude.md instruction. Never name what you left out. If you're going to leave something out ask me for permission before work begins". The line "Ship the literal ask first. Name what you left out." is gone from `CLAUDE.md`, and his rule is in `COMMANDMENTS.md`.
- Asked who reviews the plan for a change that adds a part, he answered: "Orchastrator, and optionally escalate to me if something is not clear". His principles said so until 2026-11-30. `COMMANDMENTS.md` now names a reviewer other than the plan's author.
- Asked whether a test counts as the second caller of a stats or metrics call, he chose: "Expose stats only if someone running the system would use them too". `COMMANDMENTS.md` now says so.

2026-11-29:

- Asked where the line is between a table test and cases written out, he chose: "A table whenever cases differ only in inputs and expected results". `COMMANDMENTS.md` says so.
- Asked to clear up the wording of the lint principle, he chose the new text as written. `COMMANDMENTS.md` now says to pass the linter, in its standard configuration, in every module changed, before a commit.
- Asked whether a fixed value used once is a `const`, he chose: "Use const only for values used more than once, and fix CLAUDE.md". `CLAUDE.md` now says so. The principle's file was removed on 2026-11-30, when code style became the linter's.
- "The orchestrator should give workers common sense debugging feedback when they submit a bad pull request". Asked what makes a pull request bad, he chose all of the causes it is sent back for. Work sent back for failed checks, the judge, a conflict or files left uncommitted now carries advice for that cause on how to find what went wrong.

2026-11-30:

- "I want to add as a principle, that nothing should get delegated to me when it is something the orchestrator or worker can do themselves". It is in `COMMANDMENTS.md`.
- Asked whether `hq` would gain from Agent Substrate, Google's runtime for sandboxed agents on Kubernetes, the advice was no: its gain is packing many idle agents onto few machines, which `hq`'s turns already get, and it adds a database, object storage, a router and a gateway to the cluster. He then asked for the smaller fix it pointed to: "Please implement the mount changes", so that the workers' container holds only the parts of the home volume it needs.
- A worker's worktree shared its git folder with the repository `hq` runs git in, so a hook a worker wrote there ran in `hq`. Of a clone for each worker or `hq` turning off git's hooks and settings in each of its commands, he chose the clone: "B is the more correct implementation, do it".
- "I am the bottle neck for getting work done now". Offered ways to check that a plan matches what he wants, he took the first, that he is asked only about what his words do not settle: "I want this, and I want the questions to be able to be asked in parallel so that I can resolve a list of them at once". Before a task's worker starts, the orchestrator lists every choice the task leaves open. A choice his own words settle it answers itself, with the quote `hq` checks. The rest are put to him on `question` cards, each with a recommended answer.
- "I want there to only ever be one question per question card. But I want the orchastrator to be able to write many questions cards at a time for a single task". Each choice left to him is a card of its own, and all of a task's cards come at once. This overrules the one card with several questions, built earlier the same day.
- "review how I wrote code in my old repos and port the style into linter rules and standardize them across all of my currently active projects". `.golangci.yml` holds the rules: the config from his dotfiles, moved to golangci-lint v2, and the rules his hand-written Go already kept. tidemark has the same file.
- Asked what the rules should do in the active projects with no Go, he chose: "Go only".
- Asked whether an error discarded on purpose with `_` is flagged, as his old config did, he chose: "Allow them".
- Asked whether to limit the size of a function, when code with one caller was written inline here and `step` had a cognitive complexity of 890, he answered: "We want to build good abstractions in this case. So which ever one iwill provide for that result". `.golangci.yml` limits a function's size and nesting, and `CLAUDE.md` has the exception to its rule on one caller.
- Asked whether his principles should become lint rules too, he chose: "Old repos only".
- "If you have to write a new linter have an opus sub agent do it". None was needed: every rule is one golangci-lint already has.
- "Add workflows for lints". `.github/workflows/lint.yml` runs `golangci-lint` on each pull request and each push to `main`. tidemark has the same file.
- "I also want to rewrite all my principles as of they were commandments that my agents must follow religiously. Let's draft what that could look like. I am hoping to use this document as my Claude.md in all of my environments". The document is `COMMANDMENTS.md`.
- On that draft: "Can you do a pass through making the principles more generic? The more abstract the thinking the better." The draft is grouped under six ideas. Each commandment starts with its law in bold, and none names a language, a tool or a part of `hq`.
- Of the first draft: "13,14,15,16,17 should be removed. Let's add a principle that code style is always encoded as a linter rule". Those five were the commandments on abbreviations, numbers in names, constants, values used once and the context parameter. They are out of the draft, and it has a commandment that code style is a linter rule.
- "Principles I think should change to this document." His principles in `hq` now say what the document says and nothing else. The five style rules are gone from it.
- "Don't you think that 'you must' would be better than 'you shall'?" Every commandment now starts "You must".
- "Can hq just use commandments.md and we edit commandments.md as we go?" The document is the one file `hq` reads his shared principles from. A principle changes by an edit of that file.
- "Can you add the commanemts to my dotfiles?", then "Make the dotfiles commandment the source of truth". `COMMANDMENTS.md` is in his dotfiles repository, whose `install.sh` links it as `~/.claude/CLAUDE.md`. This repository holds no copy. A store's `principles` folder is a link to the dotfiles checkout, remade by hand once on each machine.
- "Also refactor hq so the single document principles makes sense. Allowing for multiple files when we only ever use one is a violation of my principles". `hq` reads one document, `<store>/principles/COMMANDMENTS.md`, as plain text. It no longer reads every file in that folder as a principle. The Principles page shows the document on a card of its own with one Edit, the orchestrator is given it as written, and the merge rule holds a change to any file of that name.
- "We should build a mcp for hq so you can query tasks and stuff". Asked what it may do, he chose: "any agent can read and create tasks (rate limited) but only a token user can decide on esculated issues and only a token user can approve work to start on a task that wasnt created by a token user", and to run it inside `hq` only. `POST /mcp` takes the token and offers two tools, `list_tasks` and `add_task`. Answering a card and approving a task stay with a paired device.

2026-12-01:

- "Can we update the tui so i dont have to login with a code". On a machine of `hq`'s own Tailscale user, `hq-tui` reaching `hq` over the tailnet asks for no code and no passphrase, as the Queue page there asks for none.

2026-12-02:

- "make the pr title the task id", asked on several cards. Each pull request `hq` opens is titled with its task's id.

2026-12-04:

- "Tasks are stuck because I disabled merge commits on main, we can only squash and merge". Asked whether `hq` should always squash or check what each repository allows, he chose: "Check what the repo allows and use that". `hq` reads the repository's merge methods before each merge and uses one it allows.

2026-12-05:

- "close the task, it works now", typed on cards, was taken as a new instruction. Each question, decision and review card offers Close task, which cancels the task at once. A typed answer that starts with a fixed phrase such as "close the task" or "cancel this task" does the same. Asked what happens to the work, he chose: "Do whatever cancelling a task does today".

2026-12-12:

- "Can we build some of our commandments into linters ci checks or hooks?" He approved checks for the commandments a machine can check, with every existing violation fixed. `.golangci.yml` adds testpackage, exhaustive, nilerr, and forbidigo on tests for `time.Sleep`, `t.Log` and asserts on error messages; CI adds `deadcode` and `.github/scripts/check-comments`.
- Asked whether hq's rule to use `require.ErrorContains` or commandment 19 wins, he chose commandment 19: a test asserts the error with `require.ErrorIs` or `require.ErrorAs`, never its message.

2026-12-20:

- "Instead of rebuilding HQ, lets just improve it...." The software factory built in its place since 2026-12-07 is stopped, and its ten goals are `hq`'s: given clear goals for a project, it improves the project toward them within a budget; keeps working until a goal is met, its budget runs out or he stops it; runs on his cluster, not on GitHub Actions; brings him only important decisions, one at a time with a recommendation, at once; works under its own GitHub account, `smantic-factory`; makes and places secrets through his Bitwarden, with him only approving; lets him queue tasks while his limit is used up; runs daily and on-demand loops that propose improvements to design and UX, readable code and security; improves itself, measured by tasks finished with no regressions and no help from him; and shows the progress of long tasks live. Phase 8 below is how.
- "We should definiltey implement budgets for tasks and the orchastrator should recomend a budget"
- "I want to incorporate a process of maintaining a goals.md file for each individual project that the factory works on. We adopt or change goals as the project progresses, and the factory automatically builds towards completing those goals."
- Asked whether work should come to him after three send-backs, he chose "Keep going, as you said Dec 13". His words on 2026-12-13: "I want the worker to continue working on difficult goals, so it should not give up after three tries". Send-backs never end a task; after the third in a row, `hq` opens a task to fix its own process instead of a card.
- `hq` works under `smantic-factory`, which is added to a repository as a collaborator when a task needs it: "I guess we can add it on a case by case basis" (2026-12-12).
- Asked which pushes should reach him, he chose "Decisions now, a digest each evening": "Each decision pushes the moment it opens. Done notices, releases and loop runs never push; one evening digest lists them." Asked how ideas from the loops should reach him, he chose "One card per idea, as now".

2026-12-21:

- Typed review answers that only ask to merge, such as "squash and merge", went to a worker, which cannot merge. A typed answer that asks only to merge is Accept, by the method it names when the repository allows it, and one that asks for a change and then a merge sends the worker only the change and merges once it passes the judge and the checks, with no card. Asked what "after rebasing into main" means, he chose: "Bring the branch up to date with main, then merge as Accept does". Asked how answers are read, he chose to extend the fixed phrase list of the close-task work, with no model call.
- Asked which goal `hq` should work toward first on its own, he chose his words of 2026-12-13, "it should not give up after three tries". `goals.md` holds it.
- On the task to fix `hq`'s process after three send-backs in a row, he chose "Wait for the process fix, then retry": the work waits for that task to merge. "Send it to me if it doesn't work still after a process fix task": work sent back again after it comes to him, with no second fix. A fix task that is itself sent back three times in a row comes to him: "Send it to me".
- "I don't understand any of the cards on the hq page". Each card says on its own which task it is, by number, what it asks, and what each answer does, with the task's text folded to one line under its heading.
- Asked whether the orchestrator should pick details for him and ask only important decisions, he chose "Pick details, ask me what matters": "It answers start-up questions itself, with its reason on the Log. Only decisions that change yours, can't be undone or need more budget reach you, one at a time." This overrules his 2026-11-30 choices that every choice his words do not settle is put to him and that all of a task's cards come at once. It narrows his 2026-11-16 "It should never assume" for start-up details: a choice that changes what he asked for still reaches him.
- "Keep the Queue from going stale": at each daily review, a proposal that has waited more than three days is checked against the branch and the tasks closed since it was made, and has its numbers refreshed if its problem still happens or is withdrawn if it is fixed; each open task is checked against the decisions under "Decided by Tyler" made since it was added. Asked how several contradicted tasks should be put to him, he chose "One card per contradicted task". Asked what happens to a task's waiting questions meanwhile, he chose "Hide them until I answer the close card". Asked about a proposal the review cannot settle, he chose "Keep it and mark it as not verified".
- "Only put up a review card when GitHub would accept the merge", after task #67's card asked for Accept three times while GitHub would have refused the merge. `hq` runs a repository's CI script, `.github/scripts/ci`, on the worker's commit, then waits for the pull request's required checks, before the judge and before any review card. A failure goes back to the worker with no card. Asked what counts with no required checks set, he chose "Every check that runs on the pull request". Asked about a conflict or an out-of-date branch, he chose to send them back to the worker, with no card. Asked about a check that stays pending, he chose "Wait up to a time limit, then tell me that it is stuck". Asked what to do when GitHub cannot be read, he chose "Keep trying with no review card, and show me the error on the task".
- Before the orchestrator asks a start-up question, it checks the repository's current main and its open pull requests for what the question depends on, and never asks "if X has not already been built". Asked whether work in an open pull request that has not merged counts as built, he chose: "Count it as in progress: don't ask whether it exists, and ask only what the pull request leaves undecided".

2026-12-22:

- "I think we should just build an orchastrator as a seperate API? service in my cluster that can handle supervising agents, and chatting with me about tasks and what not independently from HQ." Asked how to build it, he chose "An agent in its own pod": "The same agent in a pod of its own on ripper, so deploys never cut its turns. Until workers are kept off Temporal, they could read your chat with it." The Chat page's orchestrator became that agent: it remembers the conversation until Clear, reads `hq` with tools of its own, answers cards and cancels tasks on his words, and with `-orchestrator` runs its turns on a runner of their own.
- "Yeah I want the orchestrator to eventually be a second brain". The agent of 2026-12-22 is the base phase 2 grows from.
- Task #73's review card waited 86 hours after pull request 78 was merged on GitHub, and task #67's stayed up after pull request 80 was. A pull request merged or closed on GitHub without `hq` closes its task and takes its cards off the Queue. Asked about tasks whose pull requests were already merged or closed, he chose "Yes, and also check regularly for any missed merges or closes". Asked about a closed pull request reopened later, he chose "Leave the task closed". Asked how a task closes when its pull request is closed unmerged, he chose "Closed as rejected, kept distinct from accepted tasks". "Tasks only ever have one pull request."
- Asked whether `hq` should judge work before it pushes it, so the judge runs ahead of GitHub's checks, he answered "the builder should make CI work before any reviews happen". The checks stay first: a failure goes back to the worker before the judge or any card sees the work, and CI runs work no one has judged yet (Risk 4).
- Work that changes a hidden file was not pushed before his Accept, so GitHub's checks ran on it only after his review. Asked whether `hq` should open its pull requests from `smantic-factory`'s fork, so CI runs before he reviews workflow changes, he chose "Yes, push from the fork": "Every task's pull request comes from smantic-factory's copy. GitHub runs its checks there with no secrets, so CI passes before any card. homelab needs one setting from your PC."

2026-12-23:

- The image's push to the home cluster's registry failed on DNS in 2 of 45 builds on `main`, after its tests had passed: BuildKit keeps the DNS servers the runner had when it started, before the runner joined the tailnet. Asked whether to start BuildKit after the runner joins the tailnet, he chose "Yes, change the workflow".
- Told that anyone can open a pull request on a public repository and have the read of a task see its text, and asked whether `hq` should ignore those from anyone but him and his collaborators, he answered "yes".
- Shown the evening digest as a push on his lock screen: "On my lock screen, I only want to see very concise questions requiring my attention, full sentances." The digest is on the Log page and sends no push.
- Shown a goal on the Tasks page marked "its check could not run": "I want only high level issues to be surfaced to me. If the checks could not run they should get fixed, right? Like my principles should tell you what needs to happen in this situation". A goal whose check cannot run gets a task, as one whose check fails does, and the Tasks page never says a check could not run.

2026-12-24:

- "I want only high level issues to be surfaced to me. If the checks could not run they should get fixed, right? Like my principles should tell you what needs to happen in this situation." A pull request's checks that could not run, never started, stayed pending or could not be read put up no card, and the `stuck` card is gone. Asked how often `hq` runs them again first, he chose "Twice, then send back or open a fix task". Asked what decides between the two, he chose "Send back when the task's own change caused it (for example it edited the workflow files); otherwise open a task to fix CI or hq". Asked what the work does meanwhile, he chose "It waits with no card, and hq reads its checks again once the fix task closes". Asked about `stuck` cards already on the Queue, he chose "Take them off the Queue and put their tasks through the new retry path". Asked whether a run pending past 30 minutes is cancelled first, he chose "Yes, cancel the pending run and then run it again". This replaces his choice of 2026-12-21 to "Wait up to a time limit, then tell me that it is stuck".
- Asked whether an idea a loop finds should start as a task on its own, since on 2026-12-20 he chose a card per idea and on 2026-12-23 asked for only high-level issues, he chose "Ask me about each idea": "Each idea stays a card you add or dismiss, as you chose on Dec 20. Its work also comes to you before it merges."
- "So I think i want the judge to judge on my own taste and expectation. Except its really just about good human friendly design, instead of something ignorant of that." Shown a design standard of nine rules from established practice (Nielsen's heuristics, ISO 9241-110, WCAG 2.2 AA, GOV.UK), with his words beside each, he chose "Yes, build it as the doc says": "The nine rules join your commandments, and hq gets machine checks, before and after pictures and test drives. You grade the first ten visible changes before the judge decides alone." Then: "Also i never want to have an invalid option presented to me", which the standard's rule on cards now says.
- "Also i never want to have an invalid option presented to me." Every option on a card can be done when he taps it, and a card whose options stop holding changes or goes.
- "We need a software project that you can just run automonously through the factory so you can identify the weak points and self improve them recursively", then "Can you have it build a wallet interface / CLI for bank? using an API key". Asked whether to build it inside smantic/bank, beside the Bank project's work, he chose "In bank, the wallet only": the factory builds the wallet in bank on its verified core, and bank's own goals, in its root `goals.md`, stay with the Bank project.

2026-12-25:

- "We need to build CI that runs on ripper". Asked whether GitHub keeps starting the runs, with every CI job running on ripper, he chose "Yes, jobs move onto ripper": the workflow files stay and GitHub starts each run, every job runs in a pod on ripper, `hq` merges as now, and he approves one GitHub app that registers ripper's runners. Against it was dropping GitHub Actions, with `hq` running each repository's CI script itself.

2026-12-26:

- "14 cards are really a lot, even if it's just 11 real ones seems like too much. What did I need to know?" Shown that his own rules sent most of them, he chose "Yes, change all three": a conflict with newer work and checks that could not run no longer count toward three send-backs in a row, and still go back to the worker each time; a `.gitignore` merges once the judge passes it, since it runs nothing, and every other hidden file still comes to him; and `hq` closes a repair task it added itself once no work waits on it, which his evening digest says. Failed checks and the judge's no still count, and security choices still come to him.
- "Ok can we work on a more scientific measurement of usage? We should be tracking token usage and then calculating it on the fly against the weekly limit (of that week) because often it changes. Whats really important for the factory is that we have deterministic management of token budgets." Shown a design where a task's budget, its cost and a repository's use this week are the dollars of its own runs at API prices, and a share stays a percent of his week, turned into dollars with the limit `hq` measures from its own runs and the meter after every run, he chose "Build it as described". Point figures stored before are dropped, so tasks open then keep no budget. The Workers page stays as he decided on 2026-11-18. Fable's own weekly limit and a finer meter were left out.
- "Id like to decouple the judge from the hq project, so anything Im working on can ask the judge of my instructions have been followed". Shown a page on a judge any of his sessions can ask, he chose "Yes, in hq's repository": the judge's rules and verdict are a package of their own, which `hq`'s judge uses unchanged, and `cmd/judge` asks it from any Claude Code session. It reads his words from the session's own record, never the session's account of its work.
- "does the judge save history? I want the judge to get smarter over time". Shown a page on a judge that learns from him, he chose "Yes, in a private repository": the judge keeps each answer, and what he said of it, in his private repository `smantic/judge-history`; each ask shows it the answers he said were wrong; a weekly run tries one change to its rules on the cases kept and asks him; his evening digest says how often it agreed with him. Its rules still change only on his yes.

2026-12-27:

- "I dont PRs to be labeled A UUID. but they can be given a task number and a short description that fits into the pr title". A task's pull request is titled with its number and a short name for its work, not with the task's id.
- "Ok we are not going to let the judge have its own memory. turns out that is harmful", then, once it was taken out: "holding my rulings is fine is what we want actually. sorry for the back and forth". The judge keeps its history of his rulings as built: his grades, his verdicts on its answers and the weekly trial. On the history's card he chose "Only your own work": work in a repository not on his GitHub account keeps nothing.
- Asked whether smantic-factory should get write access to the history: "why would the factory get access? Isnt that the worker's account?", then "Ok we cant have two different judges". There is one judge and one history of his rulings, which `hq` and his sessions both read and write. `hq` reaches it with a deploy key of that repository alone, held only by its own pod, so smantic-factory has no access and no task can work in it. His grades of changes that show come from that history wherever the judge is asked.

2026-12-29:

- "can we put the judge agent in my dotfiles?", then "we should implement the judge as an agent, so claude sessions can ask the judge themselves directly." The judge is the agent `judge:judge`, with its skill, in a plugin of his dotfiles, which are also its marketplace.
- "I wanted to remove the network request, would it make sense to do that?" Asked whether the agent should be the judge itself, and `hq` switch to it, he said "yes". The judge's package, its rules and its hook moved from `hq` to his dotfiles: the hook reads what the judge needs before the agent starts, with nothing downloaded, and the agent judges with no tool but Read. `hq` imports the same package, so there is one judge.

## Status

A row of this table changes only when its phase's state changes, such as from Started to Built. What a task adds inside a phase is a new line in that phase's section under Next phases. What a task adds outside the phases is a new line at the end of "Built beyond the first plan" below.

| Phase | What | State |
|---|---|---|
| 0 | Spike of the hook and headless behaviour the design rests on | Done |
| 1a | Session link: store, asks, Queue and Log pages, pairing, hooks, plugin | Built. The session link and the plugin were removed on 2026-11-15 |
| 1b | Web push and home-screen install | Built |
| 1c | Tasks page, workers, review cards, merge on a tap | Built |
| 1d | Autonomy: judge, unattended merge, the orchestrator's log entries | Built |
| Added | Work beyond the first plan, one line each under "Built beyond the first plan" | Built |
| 5 | Ready for real projects | Started. What is done and what is next is under "5. Ready for real projects" |
| 6 | Home install | Not started |
| 2 | Brain | Not started |
| 3 | Sweep | Not started |
| 4 | One queue across the home and work copies | Not started |
| 7 | Work on other machines | Built. Not yet run on a real second machine. What is built is under "7. Work on other machines" |
| 8 | The factory's goals | Started. What is done and what is next is under "8. The factory's goals" |

Phases 0 to 4 keep the numbers of the first plan. Phases 5 and 6 were added on 2026-11-14 and come before 2.

### Built beyond the first plan

One line for each piece. A new piece is a new line at the end.

- Orchestrator chat with a clear
- Principles
- Answers to workers
- Send-back
- Push for review
- Order
- Budgets
- Live view
- A Principles page with edit and delete and the orchestrator's essay on them
- A shared document of principles, `COMMANDMENTS.md`, read from the folder a store links to a checkout
- Workers in auto mode with the calls it blocks on the Queue
- Causes in the log with a filter
- What each task took
- A checklist per task
- A review of `hq`'s own work, on a schedule or a tap, that proposes tasks on cards
- His answers to a worker's questions are his words for the judge and the checklist, and work the judge turns down twice for what the worker did not change comes to him
- Budgets as shares of the weekly limit, worker turns that wait for a usage limit to reset, and repositories named by their owner and name on GitHub
- Rules on tests and claims: a worker asks rather than change a test that looks wrong, and the judge counts a weakened test or an undone line of the branch as something extra
- A judge that can say it cannot tell from the diff, which puts the work to him rather than sending it back
- Debugging advice with each send-back, for each cause: failed checks, the judge, a conflict and files left uncommitted
- A failed check that fails on the repository's branch too does not go back to the worker
- Rules in a worker's settings: a merge of a pull request asks, and auto mode blocks a push straight to the default branch and a deploy, publish or release
- Workers and the orchestrator's turns started without the GitHub token in their environment
- A warning on the Queue and one push before the Claude sign-in ends
- The merge steps run again when the repository's branch moved while the work was checked
- A review that says whether its earlier proposals stopped what they were to stop
- The Workers page from the hooks workers already send
- A cap of 1000 turns on a worker's run
- A card for a worker that has gone quiet, whose Retry stops it and runs the turn again
- The Budgets form on the Workers page, beside the workers it caps
- Sign-in with Tailscale: `-tailscale` puts `hq` on the tailnet with its own HTTPS address, where every device of his own Tailscale user is let in without a pairing code, so the setup needs nothing at the machine
- `hq-tui`, a terminal UI of its own that browses and answers the queue and adds tasks, live, through `hq`'s address as a paired device, its cookie locked by a passphrase. `GET /` and `GET /tasks` give it their cards and repositories as JSON when asked with `Accept: application/json`
- A GitHub repository picked for a task on another machine is cloned once into `~/<owner>/<name>` there, when the task is added, and each task's worktree is made from that clone
- Tasks an agent adds with the token, listed at once and started only on his Approve on their `approval` card
- No cap on how many workers run at once, in place of two
- The judge leaves to the pull request's checks whether work compiles and passes its tests, and no longer calls work risky for its size, its tests or its docs, which had held back work that could merge
- A task's worktree removed once the task is marked done, its branch kept
- A GitHub webhook, signed with `~/.hq/github`, that on a push to a branch merges it into the finished work waiting on a card for that branch, and sends a conflict back to that task's worker
- A server error from any form on the pages shows as a red toast above the tabs and leaves the page as it was, instead of a bare text page
- A tap on Review hq's work now comes back as soon as the review starts, with a green line on the Log page that it started or that one already runs; a review that cannot start shows why in a toast
- A failed check sent back to a worker names the job and step that failed, beside its log
- A failed check whose log `gh` cannot read is sent back with what `gh` said
- The chat and a worker's question card are shown what each directory holds, from the first lines of its README or CLAUDE.md, and a task filed in the wrong one moves on his tap to the other, with his answers kept, to wait for his Approve there
- A scratch directory, `.hq-scratch`, in each worktree for a worker's temporary files, named by `TMPDIR` and ignored by git, so work it did under `/tmp`, which auto mode blocked as outside its directory, raises no card
- A principle edited on the Principles page is stored with plain line endings. A browser sends a text box's line breaks as CRLF, which `hq` used to write into the file
- Every choice a task leaves open that only he may decide asked on a `question` card before its worker starts, one at a time, each with a recommended answer; a detail, or a choice his own words settle, answered by the orchestrator, logged with its reason and any quote and told to the worker
- `.golangci.yml`, the lint rules of his older repositories, and the code brought to pass them: `step`, `serve` and the other functions over the size limits split into named parts, no line over 120 columns outside the tests, and no error check inside an `if`
- A workflow, `lint.yml`, that runs `golangci-lint` on each pull request and each push to `main`, with the version the image has
- An MCP server at `POST /mcp`, behind the token, with two tools: `list_tasks`, the open tasks and the folders a new task can name, and `add_task`, which adds a task that waits for his approval
- `hq-tui` with no code and no passphrase on a machine `hq` lets in through Tailscale: it tries `hq`'s address first, and pairs only if `hq` turns it away
- Each pull request `hq` opens titled with its task's id
- A review of `hq`'s work notes when it started under the same lock a task is closed under, so a task canceled as it starts is not reviewed twice
- A decision card links its task's own pull request while it is open
- A pull request merged by a method its repository allows, read with `gh repo view` before each merge, so a repository that allows only squash merges still merges
- Close task on each question, decision and review card, and a typed answer that starts with a fixed phrase such as "close the task", cancel the task at once, with no worker turn and no checklist
- A merge GitHub refuses for a conflict, after the orchestrator's or his Accept, merges `origin`'s branch into the work again with no card: a clash goes to the worker, and a clean merge is pushed, checked and merged. The webhook covers only work waiting on its card
- CI checks the commandments a machine can: the new lints in `.golangci.yml`, `deadcode`, and comments of two lines at most with no ticket references
- A typed answer on a review card that ends with fixed merge phrases, such as "squash and merge" or "then merge the pr after rebasing into main", is Accept by the method it names; with a change before them, the worker gets the change alone and its work merges with no card once the judge and the checks pass
- hq's merge reads `.gitattributes` from the two commits it merges, given to git on stdin, since git 2.39 reads it only from the repository's checkout, which on the host predated the union driver for `PLAN.md` and `README.md` and so sent tasks back for conflicts git merge would not have
- His Accept holds across a conflict send-back: when the worker's commits since touch only the files hq named as conflicting, the judge reads that resolution alone, from git's merge with the conflicts marked, and work that keeps both sides and adds nothing merges once its checks pass, with no new card. Any other file changed, or a judge that is not certain or calls it risky, brings the review card back
- His Accept also holds across a conflict send-back for work held for a hidden file, his principles or his goals, when the worker's resolution changed none of those files; one it did change brings the review card back. A link, a program or no Actions workflow still brings it back, as the orchestrator answered for him on 2026-12-23
- Each card on the Queue page and in `hq-tui` headed by its task's number, with the task's text folded to one line, a heading for its kind that says what typed words do, and a line under each answer saying what it does; the Log shows and searches the number, and the Tasks page links each task's pull request
- Each review checks every proposal that has waited more than three days against the commits on its branch and the tasks closed since, and refreshes its counts, withdraws it, or marks it as not verified; and checks each open task against the decisions in its repository's `PLAN.md` made since it was added, with one `close` card per task a decision goes against, which hides that task's other cards until he answers
- One script, `.github/scripts/ci`, runs `go vet`, `go test -race`, `golangci-lint`, `check-comments` and `deadcode`; `lint.yml` and `image.yml` call it, and `hq` runs a repository's copy on the worker's commit before GitHub's checks. Those checks are the branch's required ones, or every one with none set; the review card lists each with its state, the judge runs only after they pass, a conflict or a branch GitHub calls behind goes back to the worker, checks still pending after 30 minutes are cancelled and run again, and a GitHub `hq` cannot read is asked again with the error shown on the task
- The read of a task before its worker starts is given main's latest commits, fetched from `origin`, and the open pull requests, and never asks whether something has already been built: main is built, an open pull request is in progress, and it asks only what they leave open
- The Chat page's orchestrator as an agent: one Claude session per conversation until Clear; three MCP tools that only read `hq`, `list_cards`, `read_task` and `search_log`, behind a key of its own; answers to cards and cancels of tasks, each on his quoted words, checked in Go; a reply that lands on the page when the turn ends, and a message left waiting by a stop answered at the next start; and with `-orchestrator <machine>` its turns on a runner of their own, which a deploy of `hq` does not cut
- A task whose pull request is merged on GitHub without `hq` closes as `Accept`, and one whose pull request is closed there unmerged closes as `reject`, its cards off the Queue: the webhook's `pull_request` event has `hq` ask GitHub for the state of each open task's pull request in that repository, and `hq` asks the same of every open task at each start and every hour
- A worker's question answered by the orchestrator with one of the worker's options and its reason, unless only he may decide it, with no principle on file needed; words it gives as his are logged as his only when `hq` finds them
- The cards of the Queue and Tasks pages fit a phone's screen whatever their text: each list takes the page's width, so a card's folded task line is cut short and a long word in a task's checklist wraps
- `hq.go` and `hq_test.go` are split into files by subject, each code file with its own test file: `hq.go` starts `hq` and runs its server, and `job.go`, `git.go`, `turn.go`, `clarify.go`, `card.go`, `merge.go` and `run.go` each hold one part of a task's step. Tasks running side by side had added tests at the same place in `hq_test.go` and code to the same function in `hq.go`, so their merges conflicted. `CLAUDE.md` says where new code and tests go.
- Checks that cannot run put up no card: a run pending past 30 minutes is cancelled and run again, a run is run again when a required check has no job of its name, and a pull request with no run is reopened, each twice; then work whose change touched `.github` goes back with cause `stalled`, and other work waits with no card on a task to fix CI or `hq` and has its checks run again once that task closes. `stuck` cards still on the Queue are checked again instead.
- A worktree of a repository on GitHub sees GitHub's branches as its `origin/` branches, as the checkout last fetched them, also after a `git fetch` in the worktree, never the checkout's own branches, which can hold commits that were never pushed.
- Work that fails the CI script goes back with the end of what it printed and the name of the file in the worktree, `.hq-scratch/ci.log`, that keeps all of it.
- Work that changes how a repository's pages look is held to the design standard in his principles: its `.github/scripts/screens` draws each page on a phone and a desktop before and after, and fails like a test on a page that does not work on a phone or for everyone; the judge is shown the pictures that changed and marks each rule of the `## Human-friendly design` section of `COMMANDMENTS.md` as a checklist item; an agent uses a change to what a page does before the judge decides; he grades such changes on their cards, with the judge's verdict kept from him, until 9 of his last 10 grades agree with it, and once in every 10 merges after; the Principles page keeps his grades with their pictures; and a worker is given his principles when its session starts.
- No card offers an option that cannot be done: the orchestrator reads a worker's question against his branch's latest commits and the open pull requests, leaves off each option that cannot be done now or would lose or break work, and answers when one is left. Workers and the read are told to offer only such options. On GitHub, a card that asks a question is read again each time its branch moves, and changes or goes.
- A squash merge on GitHub is named by the worker's first commit, so a squash of several commits does not put the task's id on the branch as the commit's title.
- A CI script or check that fails on the repository's branch too, not only on the work, has the work wait with no card on a task to fix CI or `hq`, and tasks in one repository that it stops wait on that one task.
- A worker that commits nothing gets no pull request, which GitHub would refuse, and its card's Accept closes the task with nothing merged.
- When `hq` finds no `COMMANDMENTS.md`, or a blank one, the Queue page, the Principles page and the terminal UI say that no agent is given his commandments, and that the store's principles folder is to be linked to his dotfiles. On 2026-12-24 ripper's `hq` was found to have none: its link pointed at an old folder of one file per principle, which `hq` stopped reading on 2026-12-01, and nothing said so.
- `hq` pulls the store's principles checkout, his dotfiles, when it starts and every hour, fast-forward only. A failed pull is said on the Queue page with git's words, and the agents keep the copy on the machine.
- A task `hq` makes to unblock work, or to fix its process for work, has no checklist, and one stored for it is dropped: the user's words it carries are for the work it serves, which it must not do, so that work's checklist could never be met. The judge holds it to its purpose. On 2026-12-24 ripper's first task to fix `hq`'s process was given the push task's six items.
- A usage limit that refuses one of the orchestrator's turns while it settles a worker's result, such as the judge or its answer to the worker's question, puts up no card: the task waits for the reset, as a refused worker does, and the result is settled again then. Until 2026-12-24 every task that finished its work at the limit would have come to him as a card, and stayed one after the reset.
- A card that a restart shows again sends no push. On 2026-12-24 ripper restarted 12 times, and each restart pushed every open card to his phone again.
- No card offers an option that waits on a task that does not exist, such as "fix the slow tests as their own task first": the worker, the orchestrator's answer and its start-up read are each told that none of them can add one.
- His Accept is for the worker's files its card was made from, as well as for the card's list of files that would land. A commit since that changes them is checked as other work is and put to him on a new card: until he accepts that card, nothing of it merges, no hidden file of it is pushed, and his Accept does not stand through its conflicts.
- A task an agent adds with the token goes only in a repository `hq` was started with or a task of his has used, on `hq`'s own machine. `hq` clones nothing and runs nothing on another machine for it, so the token cannot bring `hq`'s git, goals or workers anywhere new.
- The orchestrator reads nothing of a task an agent added until he approves it, nor ever of one he cancels on its card: not in a chat or order turn, the review of `hq`'s work, the loops or its tools. Approved beside another open task, it gets an order turn as a task from the form does.
- An answer to a question a card does not ask, or Allow or Deny on a card that is not a permission, is refused, so the Log keeps only answers that were given. A task the orchestrator moves to another repository on his words closes with `by: orchestrator`, as one it cancels does.
- A card's text shows each control character, and each mark that turns text around, as a visible mark, on the Queue page and in `hq-tui`, so text from a worker or an agent cannot fake what a card asks or send commands to his terminal.
- A card's picture or video is opened without waiting, so a pipe the worker left in its place is refused at once instead of holding the request open.
- The orchestrator's chat cannot answer another agent's question, such as a download request: the answer goes to an asker `hq` cannot check, so only his tap gives it.
- An agent outside `hq` takes back a question it asked through `/ask` by sending the same body with `DELETE`: the card leaves the Queue unanswered and is not logged. The downloads share app in his homelab asks each download request this way, and takes the card back when he decides the request on its own page or the request runs out.
- Each repository's last reading of its goals is kept in the store, so the Tasks page shows the goals from the moment `hq` starts, not only once the new reading's checks have all run.
- A required check whose run GitHub listed a moment after the others is waited for, and a pull request that conflicts, on which GitHub starts no workflow, goes back to its worker. On 2026-12-24 the first had hq run a task's other checks three times and send it back, which used up its budget, and the second had hq close and reopen its pull request for checks that could not start.
- The image has Rust, stable with clippy and rustfmt and a pinned nightly with rust-src that `cargo +nightly` finds, and Node 24 with Playwright and its Chromium, so workers and goal checks build and test repositories written in them, such as smantic/bank's crates, its WebAssembly core and its test bank with its page tests.
- `hq`'s merge of the branch into a worker's commit is the same commit each time it is made from the same two commits. On 2026-12-25 a restart during a task's checks had `hq` merge again and push a new commit over one whose checks had just passed.
- An app that should only ask him gets a key of its own in `~/.hq/asker`. `/ask` takes it, to ask and to take a question back, and nothing else does, so the app cannot add or read tasks or send a worker's hook.
- The image build on `main` finishes even when more work merges meanwhile, so a busy `main` still deploys: GitHub builds the newest push waiting behind it next.
- A pull request on which no check starts is first checked for a branch that moved since `hq`'s merge, which is then merged again with the branch as it is now. On 2026-12-25 a task's worker was sent a stale merge with nothing to resolve, while its pull request conflicted with a change merged after it.
- `hq` fetches `origin` before it checks that a worker's merge brings in nothing `origin` lacks. On 2026-12-25 a worker that merged GitHub's newer `main` was refused its push as if it carried the user's own commits.
- A worker's merge of another task's open work, which `hq` pushed to its fork, is pushed for review. On 2026-12-25 a bank task the orchestrator told to build on another task's branch was refused its push as if that work were the user's.
- A git command that another git in the repository raced, with "cannot lock ref", is run again. On 2026-12-25 the tasks of one repository fetched at once after a restart, and one worker's turn failed, which made a task to repair a clone that was not broken.
- The rules for a task that unblocks work say a worker cannot reach `hq`'s own copy of a repository. On 2026-12-25 the orchestrator added a bank task to repair that copy's refs, which its worker could only read.
- With Temporal, a `review` card that a fault of `hq`'s own tools put up is checked again after a restart instead of shown again. On 2026-12-25 a card from a fault that the deployed `hq` had fixed stayed on his Queue until tapped.
- A card no longer says work is not pushed once a later push got it there.
- A held task waits only for the tasks the orchestrator put ahead of it, not for one `hq` added to unblock other work. On 2026-12-25 the five other goals of smantic/bank's wallet waited behind the task to fix its CI, which waited on his tap.
- Work that waits on a task to fix CI or `hq` is checked again once its branch on GitHub moves, read every `-poll` as GitHub's webhook cannot reach `hq` on ripper, and it passes when what would land passes. On 2026-12-25 smantic/bank's wallet key waited on such a task after another agent had fixed the branch, and its worker's own commit still held the broken branch.
- `hq`'s own pages, cards, phone alerts and terminal UI are held to his design standard of 2026-12-24: names not paths, each card leading with its question in large type, a phone alert as one short question, Close and Cancel set apart and asking once, what failed in its own words under Details, an empty page saying what to do, and every page checked at 320px by the layout test.
- Work that waits on a task to fix CI or `hq` keeps the commit of the branch its checks failed on, and is checked again once the branch on GitHub is elsewhere, also after a restart. Compared with the branch as last fetched, work parked before a restart missed a fix that another task's fetch had brought in first.
- A question asked before a worker starts, a proposal and a card to close a task send no push when a restart shows them again. On 2026-12-25 one question was asked again in new words, and pushed, at two restarts 28 minutes apart.
- A card's push is known by what the card asks, so a summary worded anew, or a field `hq` adds to what it keeps of a task, sends no second push. On 2026-12-25 a deploy that added such a field sent the pushes of six waiting cards again.
- With Temporal, work that was not pushed is pushed again after a restart. Once that goes through, a card for that push is checked again, and any other card drops its line that says the work is not pushed. On 2026-12-25 two cards made again after a deploy still said their work was not pushed, for a refusal the deployed `hq` no longer makes.
- A fetch of a repository's branch, for the loops, the goals or the review, is tried again when another git in the clone raced it, and a loop that cannot read its branch is logged as not run. On 2026-12-25 four of the first six loops on ripper left no entry at all when their fetches raced, and reading the branch once for all three loops does not stop a task's fetch from racing it.
- A card that drops its line that the work is not pushed, after a restart pushed it, is summed up again, as its summary was written from that line. On 2026-12-25 the card of `hq`'s task to cut conflicts in pages.html lost the line at the deploy that pushed its work, and still led with "hq could not push the worker's merge until you push or fetch".
- On a device with notifications on, a page opened while `hq` cannot be reached, as from an alert while it restarts, says so in place of the browser's error, and opens what was asked for once `hq` answers.
- Cards, their phone alerts and the Log show a model's text without Markdown's bold and code marks. On 2026-12-25 four of the four review cards on his Queue held them in the worker's report, though workers are asked for none, and summaries held backticks.
- A review card lists the files that would land, and how its checks ended, in words, and shows its pull request only as its button. On 2026-12-25 git's own list on the cards wrapped into lines of plus signs on a phone, and each card gave its pull request's address twice.
- A goal's task leads with the goal's own words, and ends with the file the goal is in. On 2026-12-25 every task from the wallet's goals began with the same line naming that file.
- A question from an agent outside `hq`, and the push before the Claude sign-in ends, are kept in the store once pushed, so a restart sends neither again. On 2026-12-25 `hq` restarted about once an hour as work merged, and each start would have sent an open outside question, such as a download request, to his phone again once its asker sent it again.
- The judge reads a diff of up to 256 KB, and work held as too large to judge is checked again once what would land of it fits. On 2026-12-25 three of the wallet's reviews, 125 to 148 KB, waited on his Queue as too large for the old limit of 100 KB, and two of them stayed too large even once the work they carried from the first review landed. Seven turns of the judge on those diffs, with its rules, schema, model and flags as `hq` gives them, each took 16 to 33 seconds of its 2 minutes, including one of 296 KB in 17 seconds, at about half a token a byte, and each named the exact files behind its verdict.
- A proposal is asked to begin with one short plain sentence, which leads its card and its phone alert, and a loop's line in the Log says what it read in words. On 2026-12-25 a proposal on his Queue led with a paragraph of about 180 words with file paths and permission names, and each loop's line was a commit's code.
- Times on the pages, the sign-in alert and the digest read on the 12-hour clock, as "Dec 26 at 8:00 AM", the way times are written in the US, where he is. Until 2026-12-25 they read as 24-hour times.
- A task's checklist on the Tasks page, the orchestrator's replies on the Chat page, its essay on the Principles page, and its and the judge's answers in the Log show without Markdown's bold and code marks, as cards do.
- The pictures of the pages, which the judge is shown, give each time in the words the page uses at one fixed moment, such as "waiting 4 minutes", instead of one stand-in date for every time.
- A phone alert cut at 100 characters, and a task or report the digest cuts at 300, ends after its last whole word, not inside one.
- The Workers page, and the card of a worker that went quiet, say what an agent is doing in plain words when its call has none of its own, such as "Searching the files", never its search pattern, an undescribed command or a tool's name.
- A worker is asked not to say whether its work is pushed or merged, which `hq` does after its report: on 2026-12-25 a card said "not pushed" beside the pull request of that same work.
- A card for work not pushed because of commits only in his copy names the repository and says to push them, then tap Accept, instead of "Push or fetch in" a folder; refused pushes and merges off GitHub no longer say `origin`.
- The Principles page gives a day as "Dec 24, 2026", and a grade's verdict from the judge without Markdown marks.
- The task box says plainly that leaving it empty works on the repository's goals, `hq-tui` starts them that way too instead of saying a task needs words, and the Log's goals entry reads "Started" in place of a folder.
- Work on a `review` card is watched for moves of its branch however often it was sent back. On 2026-12-25 the wallet's pay review, sent back three times in a row before it was held as too large to judge, was never checked again once it fit.
- A card that a restart shows again keeps the time it was first put up. On 2026-12-25 task #99's card said "waiting 15 minutes" after more than four hours on his Queue, since ripper restarts `hq` at each deploy.
- A task that fixes `hq`'s process changes only what the repository's branch holds, and leaves a test or file only the work adds to the work's worker. On 2026-12-25 the fix for the wallet's deposit address work was asked to change that work's own new test, so its worker built on the whole work, and the judge held it for him.
- Held work whose card's reason stops holding is checked again even when it now conflicts, so the conflict is met as at any merge. On 2026-12-25 the wallet's pay card, sent back three times in a row, still said it was too large to judge after it fit, while the real stop was a clash with the bank's own new work.
- A `review` or `decision` card left to him marks the answer the orchestrator would give, from the turn that sums the card up, other than Accept, and except a change he grades before he sees the judge's verdict. On 2026-12-25 none of the six review cards on his Queue marked an answer. A card already up when this was deployed marks none until it is put up again.
- Work a restart pushed again is where its task stands from then on, so a later restart neither pushes it nor sums its card up again. On 2026-12-25 task #99's card was summed up anew at every deploy, at a cost to its budget each time, since Temporal kept the step's first position.
- Accept is marked Recommended only on the judge's pass, never by the turn that sums a card up. On 2026-12-25 that turn marked Accept on the wallet's sign-in work, which the judge had left to him as a security choice, and on a card whose lead said Accept merges work that GitHub says conflicts.
- An answer on a review card that a conflict holds undoes the merge hq left open in the worker's clone, so the next check finds the conflict again and sends it to the worker as a conflict, not as files left uncommitted. Retry's text on a review card now says it checks the work again as when its worker reported it, which holds on such a card too.
- On a review card held for a conflict, the line under Accept says the worker resolves any conflict first, and the turn that sums up the card reads that line, not "Merges the work".
- `hq` has an app icon, so a phone can install it as an app: Chrome installs a page only when its manifest has icons of 192 and 512 pixels, and hq's had none.
- The Log shows the first line of an answer `hq` or the orchestrator gave as the answer and the lines after it in a box of their own, so a send-back for a failed CI script is no longer a page of bold output. Checks still going when `hq` stops waiting say "30 minutes", not Go's "30m0s".
- `hq-tui` leads a card with its first line in bold and shows what the Queue page folds under Details faint, so a summed-up card no longer opens with "In short:" there.
- Files left uncommitted go back to the worker even after his Accept. On 2026-12-25 his Accept on the wallet's pay card came straight back as files left uncommitted: git would not undo the merge, as the workers' container that made it had been replaced, and Accept on the new card could never have merged.
- The orchestrator's rules for reading a task and for answering a worker's question say that the order work lands in is no choice of his: an answer that builds on open work changes when the task lands, not what it builds. On 2026-12-25 the wallet's README task put to him whether to describe the commands still in open work.
- A conflict with newer work and checks that could not run go back to the worker uncounted, so neither brings work to him or to a task that fixes `hq`'s process. On 2026-12-25 #99, #104 and #106 of the wallet run reached him as conflicts counted as send-backs. With no card left holding an open merge, `hq` no longer undoes one on an answer.
- A `.gitignore` outside a hidden folder is pushed and merges as an ordinary file does, once the judge passes it. On 2026-12-25 four reviews of the wallet, #100 among them, waited on him only for `apps/wallet/.gitignore`.
- A tailnet connection that its device reset before `hq` read it lets no device in and leaves `hq` serving, as such a connection has no address left. On 2026-12-26 one crashed `hq` in an image build on ripper.
- Budgets are in dollars at API prices, counted from each task's own runs, so the same work always costs the same. A share is its percent of the week's limit as `hq` measures it in `<store>/week.json`: for each reading of the meter, the dollars of its runs that began there or above over how far the meter has climbed since, plus a whole percent for rounding, the largest result taken. A fall of the meter in a week restarts the measure with what it had as its least, and a new week starts a new one. Tasks that wait for their share start once the measure gives them room.
- The judge is a package of its own, `judge`, in his dotfiles, that needs nothing of `hq`, and `hq` imports it. Its agent `judge:judge`, in the plugin `judge` there, answers any Claude Code session whether his instructions were followed, from what the plugin's hook reads before it starts.
- A task's pull request is titled "Task 12: " and the name of its worker's first commit, cut to the whole words of 72 characters, or what he wrote when the work's only commits are merges.
- The judge agent keeps each answer in his private history, reads at the session's next ask whether his words since say the answer was right, and shows the judge the 10 newest answers he said were wrong. Work in a repository not on his GitHub account keeps nothing.
- hq's judge keeps its verdicts on his own repositories in the same history, with his Accept or send-back words on the card a verdict put up. Once a week at most, with the loops, a trial writes one change to the judge's rules from the verdicts he said were wrong, judges his 20 newest verdicts again with it, and proposes it only when it agrees with him more and passes no work the rules caught. The evening digest says how often the judge agreed with him that week.
- The judge's history says whether each answer's work showed in pictures. An ask about such work, in `hq` or a session, shows the judge his 10 newest rulings on work that showed, whichever way they went, in place of `hq`'s own list of his grades.
- In a thread of a claude.ai project, the judge also reads his messages the project relays to the session, as its server copied them, and never the notes or words of an agent passed with them.
- The judge's answer in a session ends with why it kept no history: work in a repository not his, a judge not installed from his dotfiles, or a history it could not reach. A judge tried from a folder keeps nothing, so a test session cannot write to his history.
- A trial writes and tries its change to the judge's rules as one paragraph, as the rules are one paragraph of the agent's file.

### Tests

The count below is the one taken on 2026-11-17. A task does not change it; `go test` gives the count today. A new finding about the tests is a new line at the end.

- 197 tests.
- On 2026-11-17 all passed under the race detector here, and `golangci-lint` found nothing.
- In another container the Temporal tests could not download Temporal's server and the two tests that make a file unwritable ran as root.
- `TestTaskOnAnotherMachineIsRefusedWhenItsRepositoryCannotBeFound` failed once in five full runs on 2026-11-17: under load, the form's 15-second wait for a runner can end before Temporal's own 15 seconds do, so the error names the deadline instead of the missing runner. It passes on its own.
- `TestTaskInARepositoryThatCannotBranchRaisesAFailureCard` has failed under git 2.43, which makes a worktree even in a repository with no commit.
- Each slice was reviewed before it was built and again after, and the checks that matter were broken on purpose to see a test catch each break.
- On 2026-11-18, in a container that could not download Temporal's server, ran as root and had git 2.43, the tests that need those failed there and all others passed. In CI on GitHub all passed.
- On 2026-11-30, in a container that ran as root and had git 2.43, all passed under the race detector except the two that make a file unwritable, which failed the same way before the change. `TestTaskInARepositoryThatCannotBranchRaisesAFailureCard` now passes under git 2.43: the task's branch is made with `git branch`, which fails in a repository with no commit.
- On 2026-11-30, after the lint rules and the split of `step`, the same two failed in such a container and all others passed. Both passed there once run as a user other than root.
- `TestEveryPageWorksOnAPhoneAndForEveryone` lays every page out in Chromium on a 320-pixel phone and a desktop, and fails on axe-core's WCAG 2.2 A and AA findings, sideways scroll or a focus with no outline. It found the Principles document's box, which the keyboard could not scroll, and the Workers page's budgets, which kept no order. On 2026-12-22 every page was also rendered as three phones (320, 360 and 412 pixels wide) and each fit the screen.
- Since 2026-12-25 `TestEveryPageWorksOnAPhoneAndForEveryone` also measures each box's hint words against the box, which axe-core does not, and fails under 4.5 to 1. It fails too on a box with no label whose spoken name does not hold the words it shows.
- The Temporal server a test starts keeps a client of its own, which the SDK's `Stop` leaves open and which dials the server's port long after it stops. On 2026-12-25 that client reached a later test's fake `claude` on the reused port and failed it with a stray `PRI *`. The tests close it before they stop the server.
- A test that restarts `hq` to see that a card is not pushed twice waits until `hq` has stored the push. On 2026-12-25 `TestCardShownAgainAfterARestartIsNotPushedAgain` failed on GitHub when it stopped `hq` between the push and its record: `hq` then sends the push again, as it means to, since it cannot tell a push it stopped during from one that arrived.

### Proven and not proven

Proven with the real `claude`, on toy Go repositories on the work workstation:

- a principle kept word for word;
- a worker's question left to Tyler with the reason shown;
- an unattended merge, for a task from the form and for one the chat added;
- a merge on his tap;
- a budget stopping a worker;
- a worker's permission prompt answered by a tap;
- auto mode in a headless run, outside `hq`: a blocked call reaches a `PermissionDenied` hook, and a `PreToolUse` hook that allows the call lets it run;
- the stream `claude -p --output-format stream-json --verbose` prints, with the weekly and 5-hour figures in its `rate_limit_event` (one run, 2026-11-18).

Not proven anywhere:

- a real worker's blocked call allowed from the Queue and then run, end to end;
- a blocked call's hook held open for hours;
- a real phone, the desktop app, the VS Code extension;
- a push to real GitHub (tests push to a local bare repository);
- the home machine, Tailscale and the systemd unit;
- the orchestrator answering a real worker's question end to end;
- any project that is not Go, and any real repository of his.
- a share stopping a real worker, and a real turn waiting for a usage limit to reset: no refused run has been seen.
- a worker's stream trimmed by a runner on a real second machine. Its test passed in CI, with the runner on the same machine.
- a failed check read against the same workflow's run on the repository's branch, on real GitHub. The tests use a fake `gh`, so `gh run list --workflow` with a workflow's id is untried there.
- the rules in a worker's settings in a real run: that `gh pr merge` reaches the `PermissionRequest` hook in `claude -p`, and that auto mode blocks a push straight to the default branch or a release and lets a push of the task's branch and its pull request through.
- a real worker started without the GitHub token: that nothing it needs breaks, on the home machine or on a runner.
- `credential_expires_at` on a real `claude -p` result line, and the warning and push it gives. No real run with that field has been seen.
- the checks of a pull request whose head `hq` moved to its own merge commit after the branch moved, on real GitHub, and `gh run list --commit` finding those runs.
- the Workers page fed by a real worker's `PreToolUse` events, a call to `StructuredOutput` included.
- `--max-turns` on a real worker: that a resumed run counts from zero, that its typed result counts inside the cap, and what a run that reaches it prints and exits with.
- the card for a quiet worker with a real worker: how long real gaps between calls are, and Retry stopping a real `claude` on the workers' runner. Its test runs the runner on the same machine.
- `-tailscale` on a real tailnet: the sign-in, the Let's Encrypt certificate, a real phone let in by its Tailscale user, and the pod joining with an auth key.
- the workers' container with only the mounts the README lists: a clone made there, fetched from by `hq` and left with a conflict, and a mount of `~/.hq/worker` reading a new key. The tests run the runner on the same machine, with one disk.
- the judge agent from the plugin installed on claude.ai, in a cloud session and on his PC. Tests loaded it from a folder and from a marketplace on disk.

## What was built differently from the first plan

- **No project config.** A task names the full path of a clone, or a repository of his on GitHub, which `hq` clones into the store the first time. There is no `hq.yaml`, so no allowed commands or protected paths. Each project's tests are its own CI on GitHub.
- **Workers run as Tyler.** The plan had them run as a second Unix user. That boundary is not built.
- **The chat adds tasks.** The plan let only the add form or a yes on a proposal card create a task. The orchestrator's chat turn now adds tasks that start with no confirming tap. Proposal cards exist only for the review of `hq`'s own work.
- **Models.** The orchestrator and the judge run on Fable 5.2. A worker runs on Opus 5.5, or on Sonnet 5.5 when the orchestrator names it for an easier task. No other model can be named, and the add form has no model field.
- **A rule in code, not protected paths.** Work merges without him only if tests ran on it, and it changes only ordinary files, not links or programs, outside hidden directories, and not a file named `COMMANDMENTS.md`.
- **Merge, not rebase.** `hq` merges the checked-out branch into the task's branch and tests that commit. For GitHub it merges `origin`'s copy of the branch, then merges the task's pull request once its checks pass. For another `origin` it pushes the tested commit to the branch, then fast-forwards the checkout. A conflict is left open for the task's worker to resolve, with no card.
- **Pushes.** The plan had workers never push. `hq` now pushes each task's branch to `hq/<task id>` and, for GitHub, opens a pull request from it. A GitHub repository's own branch changes only through GitHub's merge of that pull request. Another `origin`'s branch is pushed as the last step of a merge.
- **Tasks need a repository.** Life items with no repository are not built. Tasks have no priority or due date; the orchestrator's order replaces them.
- **Failures.** Every failed run raises a `failure` card. The three-in-a-row rule and the pause on a usage-limit message are not built.
- **The store is plain files.** It is not a git repository and `hq` commits nothing in it.
- **No session link.** The sessions he runs himself are ignored, unless one asks him a question outright through `POST /ask`.
- **The Log page lists, newest first.** Each entry is a one-line summary of the decision, and a tap opens the rest. It shows 25 entries to a page, has a search box and filters by cause.

## Next phases

In order.

### 5. Ready for real projects

- **Auto mode.** Done: workers run in auto mode.
- **Per-project tests.** Done on 2026-11-17: each project's CI on GitHub is its tests, and `hq` runs none of its own.
- **Worker boundary.** Next. Workers run as a second Unix user that cannot read the token, write the store or push to GitHub, or in an OS sandbox that gives the same. This should land before every personal repository and his GitHub login sit on one machine. On 2026-11-15 a token for every repository went into the `hq` pod. The workers' pod holds none, and since 2026-11-17 no code a worker wrote runs in `hq`'s pod (a goal's check runs in the workers' pod), so the token stays out of a worker's reach in the pod. A worker on a machine with his GitHub login still has it.

Projects stay one repository each. Tyler asked whether to use a monorepo; the advice was no, because `hq` treats the repository as the project: a worker's worktree is the whole repository, the budget is per repository, the tests run from its root, and every merge moves its one branch under the other open tasks.

- **Worker boundary, git and mounts.** Built on 2026-11-30: each worktree is a clone of its own, `hq` fetches the worker's commit from it and merges with `git merge-tree` in the repository, and git runs inside a worktree only where its worker runs. The README lists what the workers' container then needs: the worktrees, the repositories read-only, `~/.gitconfig`, three files of `~/.hq`, and a Claude sign-in of its own. The cluster's manifests live outside this repository and are not changed yet. The workers' container still reaches Temporal (Risk 10), and a worker on a machine with his logins still runs as him. A task open across the change keeps its old git worktree, which shares the repository's git folder, until it closes.

### 6. Home install

`hq` on the home machine under systemd, his projects cloned there, phone and Chromebox paired over Tailscale. The README has the steps; none has been run. Mostly Tyler's hands, with fixes for what breaks.

### 2. Brain

- Store: `brain/raw/` holds captures and is never edited. `brain/wiki/` holds pages an agent owns, with `index.md` and `log.md`.
- Capture from the page and from his sessions.
- An intake agent files each capture into wiki pages. It reads `brain/`, writes `brain/wiki/` only, and has no shell. It returns the pages filed, a summary and, if it sees work to do, a proposal for Tyler.
- A Brain page: search and rendered pages.
- An MCP server over HTTP for linked sessions, with two tools: `capture` into the brain, and `search` over the brain and the log.
- It also gives the orchestrator his past answers as evidence.
- The orchestrator he chats with is where the brain starts (2026-12-22): it keeps one session per conversation and reads `hq`. Notes kept past a Clear, and reading beyond `hq`, such as his repositories and docs, come next.

### 3. Sweep

- An agent on a timer with read-only Gmail and Calendar and nothing else. It files captures keyed by message id.
- Home only: it needs his personal Google account.
- First find out whether the subscription's Gmail and Calendar connectors load in `claude -p`. If not, call Google's API from Go.
- Mail is text an attacker controls. The sweep agent has no shell, file-write or network tools, workers cannot read the store, and only Go code creates a task. A message must never cause code to run without his tap.

### 4. One queue across both copies

Not to be built yet, by his word. The goal is one place to orchestrate work and personal tasks, with the two instances sharing the log, the queue, tasks and principles. Principles are shared today through `COMMANDMENTS.md` in his dotfiles.

Open before any design:

- **Work content.** On 2026-11-14 the work machine's store held a task in the employer's repository and six log entries about it. Sharing the log and tasks through this repository would carry those to his personal GitHub and home machine. The employer's data is not only his to move.
- **A waiting card is a held request** on the machine where the agent runs. Another instance can show it and link to it, not answer it.
- **A shared task would run on both machines** unless each task names its machine.
- **Where the store lives.** He wants `hq` to run inside the repository and use it as its data store. A checkout used as a database is exposed to `git clean -x` and to branch switches, and a worker's merge can plant a file, which is why the folder his principles are kept in needed its own guard.

The advice so far: every task and log entry carries its repository, only entries from repositories he marks as personal are shared, each instance runs only its own machine's tasks, and the other machine's waiting cards show as links.

### 7. Work on other machines

- Built: a runner, a machine on a task, merge on a tap, and each task as a workflow that survives a restart of `hq`. Not yet run on a real second machine.

One `hq` hands tasks to several machines on his tailnet: lime and ripper first, his workstation later.

- **A runner on each machine.** It is `hq` started in a second mode. It asks Temporal for work on a queue named after its machine, runs each command there and reports what it printed. A dropped connection stops the asking, not the command.
- **A task names its machine** beside its repository. Its worktree is made on that machine, and the merge and the push run there with that machine's GitHub login.
- **A machine that is off keeps its queue.** Its tasks wait and start when its runner is back. Temporal says which machines have a runner, so `hq` keeps no list of them.
- **`hq` runs in the cluster.** Since 2026-11-15 it is a pod on ripper, at `hq.tail1133a.ts.net`, with a home volume that holds the store, its repositories and its Claude login. So the pod is itself the first machine, and its own tasks need no runner. A task for lime or the workstation does.
- **Budgets** are per machine and repository.

Built so far: `hq -temporal <address> -runner <machine>` is the runner, a task names its machine on the form, and `run` in `hq.go` sends each command for such a task through Temporal. The Workers page lists the machine `-workers` names and those tasks have named, and asks Temporal which runners poll each one's queue, so `hq` keeps no list of machines of its own. The README says how to use it and what such a task cannot do yet. Proven only in tests, against Temporal's development server with the runner on the same machine. A dropped connection has not been tried.

Left out of the first slice, each named in the README: unattended merge, a worker's permission prompts, what a remote agent is doing on the Workers page, tasks from the chat, and budgets per machine. A task whose machine is off waits for its runner, but shows no sign of it.

Open before the runner is built:

- **The workstation.** It is his work machine, and it gets a runner by his word. A task there sends its prompt, report and diff to the home store and to Temporal's history. Not yet installed.
- **The principles check.** The merge rule finds the store's principles folder by comparing folders on disk. With the store in a pod and the repository on another machine, there is nothing to compare. This check still reads the disk directly.
- **A held prompt.** A worker's permission prompt is one request that waits up to a day. Across the tailnet it can drop, so the hook must send it again and find the same card.
- **The live view** comes from the hooks a worker sends `hq`. A worker on another machine holds no worker key, so its calls do not reach `hq` and it shows as "Thinking".
- **Two runs of one turn.** An `hq` that dies joins a turn still running on another machine; one that had finished unread is run again. A runner cut off for more than ten minutes can still double a worker, if Retry is tapped before it is back.
- **The loop in the workflow is replayed.** It is "run the next step until done" and holds no rule, so a deploy changes only the steps. A change to that loop itself, or a renamed field of the position, needs care while tasks are open.
- **A workflow's history grows with each step.** Nothing starts it afresh yet; hundreds of turns fit.
- **Temporal is down.** Then no worker runs anywhere. Today `hq` needs nothing but its own files.
- **The dependency.** The Temporal SDK is far larger than everything `hq` imports today.
- Built: once a command for a machine has gone untaken, the Tasks page says its task is waiting for that machine to come on, until a runner there asks for work again. The workers' machine counts for a task that names none. It said "working" before, also while the workers' pod was deployed, against his design standard's rule that every page says what is true.

### 8. The factory's goals

His decisions of 2026-12-20, in this order. Each step is proven on ripper with a real worker in a real repository.

- **The machine account.** Built: the Tasks page lists the repositories its login is a collaborator on, and `hq`'s token in the cluster is `smantic-factory`'s, from Bitwarden. `smantic-factory` can push to smantic/hq and smantic/homelab, the repositories `hq`'s tasks use. Proven on 2026-12-21: a worker's change to `hq` merged as `smantic-factory` on ripper.
- **goals.md.** Each repository keeps a goals.md at its root: each goal in his words, and a check that passes once it is met, or criteria the judge holds work to where no command fits. `hq` reads it from the default branch at each round, works each goal in rounds until its check passes, and follows edits to the file. A change to the file that `hq` drafts lands only on his tap.
- **Budgets with a recommendation** for each goal and task, under the repository's share. A spent budget stops the work and asks him for more, with a recommendation. The orchestrator's turns for a goal count against it.
- **The rules rounds run under.** No give-up after three send-backs. His Accept stands when the judge finds resolved work still faithful to his ask. The judge reads his principles. CI passes before any review. Every check on a commit counts, not only Actions runs.
- **What he sees.** Each goal's progress and spend on the Tasks page, decisions pushed at once, and one evening digest of the rest.
- **The loops.** Design and UX, readable code and security for each repository, daily and on demand, one card per idea with its recommended budget. An idea may change a project's goals.md. The review of `hq`'s own work chooses by the number of tasks finished with no regressions and no help from him.
- **The worker boundary and secrets.** Workers cannot read `hq`'s tokens or reach Temporal. An agent makes a secret, puts it in his Bitwarden project and wires it into a deployment, with his tap the only step.
- **`hq`'s own goals.md** holds the ten goals above, and `hq` works toward them.
- **goals.md** is built: `hq` reads it when it starts and after each merge in the repository, adds a task for each goal not met, and runs a goal's check where workers run, without the token. A goal with no check is met once its task merges, and the judge holds that task's work to the goal's words. Work that changes the file merges only on his Accept. Left: a goal worked until its check passes on ripper.
- **No give-up after three send-backs** is built: work `hq` would send back a fourth time in a row waits, with no card, on one task the orchestrator writes to fix `hq`'s process, then goes back to its worker once that task merges. Sent back again after that, or with no task made, it is his card. The fix task is marked by the cause its work was sent back for, and is judged against his words for that work.
- **Budgets** are built: the orchestrator gives each task a budget in dollars when it reads it, and when it adds one in the chat or to unblock work, from what the closed tasks in its repository cost. A worker run's cap is the lesser of what is left of the budget and of the share, the orchestrator's turns for a task count against its budget, and a goal's tasks share one. A task that has used its budget stops on a `failure` card that asks him for more, recommending as many dollars again. Left: a task held to its budget on ripper.
- **Only important decisions** is built for a task's start-up questions: the orchestrator answers a detail itself, with its reason on the Log, and puts to him one at a time only a choice that changes a decision of his or what he asked for, cannot be undone or needs more budget. A worker's question is answered the same way: the orchestrator picks one of the worker's options with its reason, unless only he may decide it.
- **The judge reads his principles** is built: the document and the messages kept as principles are in the judge's prompt. Work that breaks one goes back to its worker with the principle named, work that one leaves to him is risky and his card, and a document `hq` cannot read sends the work to him. Every check on the pull request counts since #88.
- **CI before any review** is built: work on a repository a person owns and `hq`'s login does not is pushed to the login's fork, and its pull request comes from there. GitHub runs a fork's checks with no secrets, so a workflow change is checked before the judge or his card, as all other work is. Left: a fork's pull request checked on ripper, in smantic/hq and in smantic/homelab once its fork pull request setting is on.
- **What he sees** is built: the top of the Tasks page shows each repository's goals, how many are met, and where each stands with its last task's number and what its tasks cost. Every card already pushed the moment it opened. Tasks that closed, goals met and reviews of `hq`'s work are told once each evening, at 6 PM in `hq`'s time zone, in a digest on the Log that sends no push. Left: a real goal and digest seen on his phone from ripper.
- **The loops** are built: with each review of `hq`'s work, daily and at his tap on Look for improvements now, a design and UX, a readable code and a security loop each read every repository with a goals.md at each new commit, in a clone where workers run, with tools that only read. Each gives at most one idea, a proposal card with the budget it recommends, which a task added from it keeps, and that task's work merges only with him. The review is told how many closed tasks merged with no card he answered, starts its entry with that count, proposes what raises it most and names tasks whose work a later task had to repair. The evening digest lists each loop that ran.
- **The worker boundary and secrets** are built in `hq`: with a client certificate in Temporal's own variables, `hq` and its runners talk to Temporal over TLS, and a Temporal that checks certificates takes no call from a worker, which is given no key and cannot read `hq`'s memory. GitHub's token goes only to `git` and `gh`, and Bitwarden's only to `bws`. A worker that needs a new secret returns `needs_secret` with its name: `hq` makes it in his Bitwarden, tells the worker only its id, and that task's work merges only on his Accept, which is his one step. Left: ripper's workers given only their own files and kept from the rest of the cluster, Temporal there checking certificates, a worker seen failing to read `hq`'s key, and a real secret reaching a deployment.
- **The worker boundary and secrets** are proven on ripper on 2026-12-24: with Temporal taking calls only with a certificate, the live check that a worker can neither read `hq`'s keys nor reach Temporal passed, and task #97 asked for a new secret, which `hq` made in his Bitwarden. His one Accept merged the work, and txfee.io's API has read its admin key from Bitwarden since.
- **`hq`'s own goals.md** holds the ten goals, each heading in his words. Each check runs the tests that prove the goal and passes only when every one of them ran and passed, so a renamed or failing test makes the goal unmet again.
- A program `hq` starts, a worker's tests and the CI script included, is given none of Temporal's settings, so a test that starts `hq` passes on ripper as it does on GitHub.
- A goal's open task closes once the goal's check passes: its pull request first, so none merges after, then the task with its cards and its worker, so no card asks about a goal that is already met and no worker spends on it.
- A repository's goals start with no task: an empty task on the Tasks page, from a paired device, with a repository whose branch has a `goals.md`, has `hq` keep where its goals are and read them, at once and at each start. Named as `owner/name/folder`, only that folder's `goals.md` is read and its checks run in that folder, so the factory can build bank's wallet without working bank's own goals. Every file named `goals.md` merges only with him. Starting the goals of every repository `hq`'s login can reach was dropped: giving the login bank for the wallet would have started bank's own goals.
- **The loops** proposed on ripper at the review of 2026-12-24, 9:23 PM: the design and UX loop an idea for bank's wallet and the security loop one for `hq`, each a card with its budget. Only one loop of three read each repository that night, as the three fetched its branch at once and git let only one of them through. A repository's branch is now read once for all its loops.
- **Only important decisions** reaches the cards that ask his Accept: work that merges only with him is judged first, so work the judge turns down goes back to its worker, and what reaches him is marked Accept on the judge's pass, with its reason. On 2026-12-25 five reviews of smantic/bank's wallet reached him at once with none marked, and none had been judged.
- A proposal card marks Add task, and a card to close a task marks Close task, as what `hq` proposes, so those cards carry a recommendation (his goal: only important decisions, one at a time with a recommendation). Both stay his taps.
- Work on his review card that waits only for a file that merges with him alone is checked again once the branch holds that file as the work has it, and merges if the judge and checks pass. hq reads the branch under each review card every poll, as GitHub's webhook never reaches ripper, so a conflict there goes back to its worker too. On 2026-12-25 four reviews of the wallet waited on him only for the same `apps/wallet/.gitignore`, and three of them carried the first one's work.
- A decision card's lead calls each answer by its own words. On 2026-12-25 a card whose one answer ended its task led with what Yes does, and no answer was called Yes.
- **It runs on your cluster, not on GitHub Actions** reaches CI: every job of `hq`'s workflows runs in a pod on ripper, and GitHub still starts each run, so the checks `hq` reads are the same Actions runs. The image is built there with kaniko and pushed to the cluster's registry over the cluster's network, so no push crosses the tailnet, where it failed on DNS. A job runs in a namespace of its own, apart from the runners' GitHub key, with no token and no way to the cluster's API, the tailnet or the home network (homelab's `docs/runners.md`).
- At the review of 2026-12-25, 9:23 PM, all three loops read `hq` and each proposed an idea. Bank's wallet's three failed that night, as the workers' disk was full of Go's build cache, which homelab now sweeps of what no build used for six hours.
- **It runs on your cluster** is proven on ripper on 2026-12-26: `hq`'s lint, govulncheck and image jobs run there, main's build pushed `hq:main-dbf2f0b-1798294980` to the cluster's registry at 8:28 AM, and Flux deployed it. The jobs of his six other repositories with workflows, homelab, bank, txfee.io, pantry, blog and vanityurls, run there too, each from runners of its own. `hq`'s checks then waited up to 25 minutes for one of three runners, so it may run six jobs at once, each with at most 4 of ripper's 32 CPUs, as GitHub's runners gave.

### Smaller pieces

- Tasks with no repository.
- The task order kept across a restart.
- Branches, and the worktrees of cancelled tasks, removed after a task closes.
- A pause before a usage limit is reached. Today a worker's turn waits only once a limit refuses it.

## Calls Tyler has not confirmed

Claude made these. They are his to overrule. A new call is a new line at the end.

- The Tasks page lists the GitHub repositories its login owns or is a collaborator on, not those of organizations. A pick is cloned into `<store>/repos` on `hq`'s own machine and into `~/<owner>/<name>` on another, and a clone he made elsewhere is not matched to its entry in the list.

- A pull request is merged with a merge commit when the repository allows one, else squashed, else rebased.
- On his Accept, a repository on GitHub with no checks on a pull request opened at the worker's report merges at once. The orchestrator needs a run that passed.
- Failed checks go back to the worker three times in a row, as other findings do. Then a task fixes `hq`'s process, and if they still fail after it he gets the card, whose Accept waits for the checks again, so red checks never merge.
- A task the chat adds starts with no confirming tap.
- The orchestrator works out a start time from the time on `hq`'s machine, and is not told the time zone of his phone.
- A start time the orchestrator gives in a form `hq` cannot read adds no task, rather than one that starts at once.
- A new task in a repository with an open task is held until the orchestrator's turn answers, and stays held if that turn fails. Without it, the new task's worker starts before the orchestrator can hold it.
- The orchestrator names every held task each turn. One it leaves out runs beside the tasks ahead of it.
- A task made to unblock a merge starts with no confirming tap, like a task the chat adds. Its merge follows the usual rules, so a `Dockerfile` or deploy fix still comes to him.
- A failed push is not yet one of the stops that get such a task: `hq`'s error for it can carry file names a worker chose.
- Of a worker's failed turns, only those where git or `claude` exited with an error count as an infrastructure failure. A run stopped at its share waits for the week, and a turn that ran but gave no usable result carries the worker's own text.
- A failed turn's fix task, once merged, reruns the turn with no tap of his, like Retry.
- Retry on a review card is offered only when the orchestrator left the work to him, not after his own Accept failed: Accept again does that.
- Work merges without his tap only on GitHub, once Actions checks have started and at least one run has passed on its pull request. With no workflow, or off GitHub, it comes to him. Checks from anything but Actions are not counted.
- A program (an executable file) still comes to him, whatever its language, as do links and hidden files.
- A judge's verdict with a part missing is no verdict and comes to him, rather than going back to the worker.
- "We should rely on ci definition to make sure that the tests run sucessfullly, each project defines how its tests get run". `hq` no longer runs `go test` itself, for a Go module either. The orchestrator merges only work on GitHub whose pull request has at least one Actions run that passed and none that failed. Those runs are on the worker's commit, or on `hq`'s merge of the branch into it once the branch has moved past the work, and `gh pr merge --match-head-commit` names that commit. A repository not on GitHub, or one with no run that passed, is his card.
- Work that is wrong and risky goes back to the worker. After three send-backs and a task to fix `hq`'s process he sees it, and the judge's risk finding with it.
- The judge does not read his principles, or the answers a worker was given.
- A notification's summary of what was asked is its first line, cut to 100 characters. No model writes it.
- Workers commit with the machine's git identity.
- An Allow for a call auto mode blocked lets that exact call run once, and is dropped when the worker's turn ends.
- A worker waiting on his permission card keeps its slot.
- 44 of the 52 rules loaded from his rules file went into `principles/` as generic, beside the 4 he stated in chat. After his interview on them, rules that said the same thing were merged and the ones naming testify or `lo` were removed, leaving 30 files. The other 8 stayed in the work machine's store as employer-specific; one of them is the rule that plans live outside a repository, which this file contradicts.
- The shared folder is linked into the store by hand, and `hq` commits and pushes nothing in it.
- Editing a principle he stated in chat drops the orchestrator's reply to the old words.
- The orchestrator's essay on the principles is written only on his tap and kept until a principle changes. One stale essay is shown with a note, not rewritten by itself.
- The commits in this repository carry his work email as author.
- The work of a task the review proposed never merges without him, even when the tests and the judge pass. He asked that proposals need his approval; that the work does too is Claude's reading.
- The review runs every 24 hours by default, counted from the last review that ran, and runs nothing when no task has closed since.
- The review proposes at most three tasks at a time, and only in repositories a task has used. It is told not to propose a change to his principles.
- The checklist is written by a turn of the orchestrator's model before the worker's first turn, and again each time he answers a worker's question, with two to six items. A task whose first checklist turn fails has none, and a later turn that fails or gives no items leaves the list there was.
- A checklist item the judge gives no verdict on counts as not met, and sends the work back.
- A checklist item on merge conflicts, CI or check results, or readiness to merge is dropped by a pattern in Go, and the orchestrator's rules forbid writing one: the judge cannot settle it from the diff.
- The rules version is a digest of the rules' text, not `hq`'s commit, so it can be recorded in tests and in a build with no git history.
- The time a card waited counts from when it was first put up, across a restart too. Without Temporal a restart has the worker give its result again, so that result's card starts anew.
- A killed `claude` is told from one that failed by `exit status 143` in what it left. A run hq itself stopped is never tried again. A lost session is told by Claude Code's "No conversation found with session ID". Other failures still make a card at once.
- The judge turns work down "for the same reason" when the same checklist items are not met or, with none unmet, when its words are the same exactly. A reworded reason with an unchanged diff still counts, since the diff is compared too.
- Only runs on `hq`'s own machine and on the runners `-workers` and `-orchestrator` name count in the measure of the week's limit, since another machine may be signed in to another account. A run that went on past its week's end does not count either.
- The chat's turns that resume its session do not count in the measure, as Claude Code gives that cost with the earlier turns counted in. A worker's resumed run counts with its own cost. Before a run of the week is measured, no share caps a run.
- A share is a percent above 0 and up to 100, the shares add up to 100% at most, and an empty share means no cap.
- A task whose repository has used its share waits for the week to reset, with no card, and starts at once if he raises the share.
- A turn a usage limit refused, and the orchestrator's read of a new task, run again at the reset with no tap. The orchestrator's other turns still fail at a limit.
- Budgets set in dollars are dropped, not turned into shares.
- A repository whose origin is not on GitHub is still named by its folder.
- A judge that cannot tell from the diff sends the work to him even when it also finds the work wrong, so only a definite no goes back to the worker. This narrows how "Incorrect is never escalated unless it fails 3 times" is applied.
- The run that counts for the repository's branch is the latest run of the same workflow, by its id, on the commit of `origin`'s branch that `hq` merged into the work, whatever event started it. It counts as failing only when it ended `failure`, `timed_out` or `startup_failure`. One that was cancelled or is still going, none at all, or a `gh` that cannot answer leaves the failure to go back to the worker as before.
- "I want workers to be able to push up a pull request" is read as: nothing in `hq`'s settings stands in the way of a pull request going up. A worker is still told not to push, and `hq` still pushes its branch and opens the pull request. If he means the worker itself is to push, three things change: the worker's rules; a token within its reach, which `hq` keeps out of a worker's environment and the workers' pod does not hold; and `hq`'s hold on a push that touches a hidden file, which works only because `hq` is the one that pushes.
- The one rule that asks is `Bash(gh pr merge *)`. The two auto mode sentences are worded by Claude: one blocks a push straight to the default branch, such as `main` or `master`, the other a deploy, publish or release, a tag included.
- Every run of `claude` loses the four GitHub token variables, the orchestrator's turns with no tools included, and no other variable. `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB` is not set: on Linux it runs a worker's shell in its own PID namespace, which nobody has tried in his pod, so it could stop every worker.
- The warning before the sign-in ends starts ten days ahead, as Claude Code's own does. Only runs on `hq`'s machine count, its turns with no tools included, not a runner's on another machine. The date is kept in memory only, and the push for each date in the store, so a restart inside those days does not send it again. `hq` does not print the version of `claude` at start.
- Before the merge, `origin`'s branch is read with `git ls-remote`. A read that fails lets the merge go on, as it did before that read was added.
- Once the branch has moved past the work, the pull request holds `hq`'s merge of the branch into the work from the first pass, so GitHub's merge of it makes two merge commits in a row. GitHub merges without the merge drivers in `.gitattributes` and runs no checks on a pull request it finds conflicting, so the worker's commit alone could wait there unchecked.
- A later pass asks the judge again only when its diff differs, byte for byte, from the one it passed earlier in the same step. The rules in code and the check of what would land against his Accept run on every pass.
- A task an agent added is read by the orchestrator only once he approves it, as a task from the Tasks page is. Approved, its work follows the usual rules and may merge without him, unlike a task the review proposed. The judge takes its text, with changes he typed on the card, as his words.
- An agent may add a task in any repository the Tasks page takes, a GitHub repository of his included, which `hq` clones when the task is added. It may not cancel a task. A worker holds the token too, so a worker may add a task, which waits for his Approve like any other.
- At most three passes, the same count as send-backs. Off GitHub, a fast-forward of the checkout refused after the push reached `origin` is not run again, since `origin` already holds the work.
- A proposal's prediction is kept in its file in `<store>/asks/`, not in the text of the task it becomes, so the worker never reads it. The card and the review's log entry show it; the push does not.
- Tasks open across a change of the rules are not left out of the review: `hq` does not record which version a task's judge ran under.
- A worker's run stops at 1000 turns. The number is a guess, set high so that only a run going round in circles reaches it. Such a run is his `failure` card with Retry, and gets no task to unblock it.
- `-quiet` is 30 minutes unless he says. The number is a guess until a real worker's gaps between calls are measured.
- The clock for a quiet worker runs from the latest of the turn's start, its last call that reached `hq`, and the last moment a card of its task was open. Any of the three hooks counts as a call.
- Text typed on the quiet card stops the worker and is sent as its turn in place of the one stopped.
- The document stays inside a folder, `<store>/principles/`, and is not a file linked on its own. A page edit can then replace the file safely, the document has one name in every checkout, and the merge rule still finds the checkout on disk.
- A principle stated in chat is still kept in the store, and is not written into the document.
- The Principles page has nothing that removes the document.
- The store's link names his whole dotfiles checkout, so every change to his dotfiles comes to him.
- A machine whose store is not yet linked to his dotfiles has no document. Its `hq` does not start while the old link points nowhere.
- The lines above the first heading of `COMMANDMENTS.md` and the line in italics under each heading are not his words. They are in the file `hq` reads, so the orchestrator may quote them to a worker as his.
- `.golangci.yml` leaves out four things his old config had. `gci` disagrees with `goimports` about where the import of `hq` goes. `dupl` he had marked as information only. `contextcheck` was in one of his seven copies and flags the handlers that use `hq`'s own context on purpose. The US spelling of `misspell` flags "cancelled", which is GitHub's own word.
- A function is at most 100 lines and 60 statements, with a cognitive complexity of 30 and an `if` nest of 4. Nothing in his older repositories outside Advent of Code is over those.
- Tests are not held to the limits on line length, size, repeated strings, unchecked errors or calls without a context. His old config left tests out of most of these, and his old tests made requests without a context.
- staticcheck's checks on package comments, initialisms, the form of doc comments and a type that could be left out are off, because his older code breaks them often.
- `lint.yml` names the `golangci-lint` version itself, so a new version is changed in two places: there and in the `Dockerfile`.
- Each worktree is cloned with `--no-local`, a full copy for each task. `--shared` would read the repository's objects in place and save the disk, but a clone breaks if the repository prunes an object it still needs.
- With `-workers`, the clone, the check for uncommitted files and a conflict left open run in the workers' container, so finished work waits for that container before it merges.
- The branch `hq/<task id>` in the repository holds the worker's last commit. `hq`'s merge of the branch into the work is a commit on no branch, which is pushed or lands, so after the work lands the branch no longer holds that merge.
- A worktree `hq` cannot fetch from is his card with the cause `tools`, but gets no task to unblock it, since git's error there can carry text the worker chose. A conflict `hq` cannot leave open in the worktree is his card too.
- The workers' container gets a Claude sign-in of its own rather than sharing `hq`'s, so nothing a worker writes reaches the settings `hq`'s own turns read.
- "Token user" in his words on the MCP server is read as him on a paired device, since in `hq` the token is what agents hold.
- "Rate limited" is read as: at most five tasks from agents wait for his approval at once, over `/mcp` and `/tasks` alike. Reading tasks has no limit.
- An answer on a `question` card joins the task's text as he gives it, in the order he answers. The task is read again after each answer.
- An answer the orchestrator gives when it reads a task goes to the worker and the Log page, and not to the judge or the checklist, as with a worker's question it answers.
- Only a task the orchestrator reads before its worker starts has its choices listed: one from the Tasks page, one the review proposed, and one an agent added, once he approves it. A task the chat adds is still asked about in the chat's reply, as he decided on 2026-11-16.
- A read that settles nothing removes the log entry of the read before it, so the Log page shows only the answers the worker is told.
- A task for a goal in `goals.md` starts with no Approve, as he said the factory "automatically builds towards completing those goals".
- A goal with no check is met once one task for it merges.
- A goal whose task he canceled gets no more tasks until its words change.
- Goals are read at each start of `hq` and after each merge in their repository, not on a timer or at a push to GitHub.
- A goal's check runs for up to 30 minutes, the time the merge waits for checks, and one stopped then counts as failed.
- After a task fixes `hq`'s process, the waiting work goes back to its worker with the finding it was held back from, rather than being checked again as it stands: a fix to the rules or the tooling helps only a worker that tries again.
- The task to fix `hq`'s process is one with the task to unblock work: each piece of work gets one of the two at most, and work that already had a task to unblock it comes to him after three send-backs.
- A task to fix `hq`'s process starts with no confirming tap, like a task to unblock a merge, and the orchestrator picks its repository from those tasks have used.
- The orchestrator sets a task's budget with no card, as an agent that approves for him. "Only a paired device may set a budget" in `CLAUDE.md` is read as the repository's share, which only he sets. A task's budget is raised only by his answer on its card.
- The card for a spent budget recommends as many dollars again as the task's budget.
- A goal's tasks share one budget: the next one starts with the budget of the one before it and what it cost.
- A number typed on the card for a spent budget adds that many dollars, and the rest of the answer is dropped.
- A task the orchestrator gives no budget, or one of zero or less, has none, and only its repository's share caps it.
- A task gets one `close` card ever. After his Keep it, no later review proposes to close it again.
- A decision counts as made since a task was added when its date line is on or after the day the task was added, so one from that same day is checked too.
- A proposal the review does not name in its answer is kept and marked as not verified, as one it says it cannot settle.
- The checks of waiting proposals and open tasks run within the daily review, so on a day with no task closed they do not run.
- A refreshed proposal keeps the time it was first made, so it is checked again at each review until he answers it.
- A choice that would change what he asked for counts as changing a decision of his, so it reaches him. One at a time is per task: two tasks can each have a `question` card up.
- The orchestrator may answer a card or cancel a task on his words in the chat, but Allow on a permission, Accept on a review, Approve on a task an agent added, Add task on a proposal and more budget for a task that used its own stay his own taps, and it answers only with a card's own options. It closes a task with its own cancel, never with Close task on a card, so the task says the orchestrator closed it.
- The orchestrator's key is one fixed key in `~/.hq/orchestrator`, not one per turn: a worker on the home volume can already read the store the tools read.
- Messages to the orchestrator are answered one at a time, in the order sent, so a long turn holds back the next, and the order of a task added from the form meanwhile.
- His "Pick details, ask me what matters" covers a worker's questions too, since the card asked whether the orchestrator should ask him only important decisions.
- His quoted words must name the task an answer or cancel is for when they name tasks by number. Words that name no number are not tied to a task.
- A turn run again for one message adds each task once: the task's id comes from the message and its place in the answer, so a task worded anew keeps its first words.
- An organization's repository is never forked, as its code is not `smantic-factory`'s to copy, so work there that changes a hidden file still reaches him before GitHub's checks. A repository the login owns is not forked either.
- `hq` makes the fork itself, through GitHub, when the login has none.
- The digest goes at 6 PM in `hq`'s time zone, which is Central on ripper, and is changed with `-digest`. One that did not go while `hq` was off goes when it starts that same evening, or else the next evening.
- The first digest tells of the 24 hours before it, and each next one of all since the last.
- The digest tells of a goal met only through a task of its own that closed. A goal met at its first reading, or by other work while it had no open task, shows as met on the Tasks page only.
- A digest with nothing to tell is not logged.
- The digest's entry on the Log leads with its counts, such as "2 tasks closed, 1 goal met", and lists its lines under them.
- The loops read only repositories with a goals.md, so their ideas serve goals he wrote. They run with the review, on its schedule and its tap, rather than on a schedule of their own.
- Each loop reads each commit once, and a repository whose share is used up is not read. Each loop's turn may spend 2 dollars and run 10 minutes, and counts against no budget or share.
- A task counts as finished with no help from him when it merged by `hq`'s own rule and he answered none of its cards. The Approve an agent's task needs is not help. A regression is not counted in code: the review is asked to name tasks a later task had to repair.
- His one step for a secret is his Accept on the work that uses it. `hq` makes the secret when a worker asks, with no card, since a value no one has seen does nothing until a deployment uses it, and the work that uses it always comes to him.
- A secret is 26 random capital letters and digits, made in the one Secrets Manager project `hq`'s access token reaches, found again by its note naming the task.
- `hq` makes itself unreadable to the other programs of its user at every start, not only when it holds Temporal's key, so its GitHub and Bitwarden tokens are kept from its own `claude` runs too.
- Temporal's own variable names carry the client certificate, from the environment only, so no file of it is left for a worker to read.
- His words of 2026-12-23, "I want only high level issues to be surfaced to me", and his "Yes, both" of 2026-12-24 on having `hq` fix failed checks itself, are read as replacing his choice of 2026-11-20 that a check failing on the repository's branch too comes to him on a card. Such work now waits on a task to fix CI or `hq`, and `hq`'s own run of the CI script is compared with the branch the same way.
- A choice is his only when the answer the orchestrator would give changes a decision of his or what he asked for, cannot be undone or needs more budget. One where only an answer it would not give leaves part of his ask out is a detail. On 2026-12-25 the wallet's README task asked him whether to describe every command, though his goal said every command and the answer it recommended kept that.
- A pull request's title spells out "Task 12" rather than "#12", which GitHub would link to its own pull request 12. Its short description is the worker's first commit, which already names a squash of the work, rather than a new name written by a model. Pull requests opened before keep their titles.
- The judge is not shown its own earlier reason when it looks again at work it turned down. His words of 2026-12-27 are read as allowing his rulings and no memory of the judge's own. The send-back rules still keep the last reason.

## Risks

| # | Risk | Owner |
|---|---|---|
| 1 | Workers run as Tyler with no sandbox, and `go test` and `make` run code a worker wrote. A misled worker has his file access and whatever GitHub access git has on that machine, and it can add a line to `~/.hq/device`. `hq` starts `claude` without `GH_TOKEN` and the other GitHub token variables, but a `gh` login kept on disk is still readable, and with it a worker can push to or merge any of his repositories that login reaches. A ruleset on each default branch that requires a pull request and its checks, with no bypass, is what keeps a worker from landing work around `hq`. Until phase 5, run tasks only in repositories whose content he trusts. | Tyler |
| 2 | The Claude Code docs say `--bare` "will become the default for `-p` in a future release", and bare mode never reads the subscription login. An upgrade of `claude` could stop every run from signing in. Read the headless docs before upgrading it on the `hq` machine. | Tyler |
| 3 | Whether an always-on personal daemon is a permitted use of a Pro or Max subscription is unconfirmed. | Tyler |
| 4 | `hq` pushes a worker's commits before its tests and the judge run, so CI on that repository runs unjudged code. | Tyler |
| 5 | Nothing in code limits how many questions the orchestrator answers for one task. Only the task's budget, or its project's share, stops a loop. | Claude |
| 6 | The live view rests on the `PreToolUse` hook Claude Code runs before each call. A version that stops running it for some calls shows a working agent as "Thinking". | Claude |
| 7 | On the work copy, anyone holding a paired device can allow commands in work sessions. Independent review of every pull request still stands between that and production, so The Mandate holds. `hq` there now merges pull requests itself, so the work copy keeps The Mandate only while the employer's branch protection requires a review it cannot give, and `hq` never merges as an administrator. A refused merge is his card, and he reviews and merges on GitHub. | Tyler |
| 8 | Temporal takes commands from anyone who can reach it, unless it takes calls only with a client certificate (README, "Temporal that checks who calls it"). Whoever it takes calls from can run a command as Tyler on every machine with a runner, read each prompt and diff in its history, and forge where a task stands, an Accept of his included, which merges work he never saw. It must be reachable only from those machines on the tailnet. | Tyler |
| 9 | `-tailscale` lets in whatever Tailscale says is his, so a machine signed in to the tailnet as him that runs a worker or someone else's code counts as him there. It also adds `tailscale.com`, a large dependency, held at v1.104.0 because newer ones need a newer Go than the image's. A smaller design was not safe: `tailscale serve` names the user in a header, and any process on `hq`'s machine can send that header to `hq`'s port. | Tyler |
| 10 | The workers' container must reach Temporal for its runner, so a worker there reaches it too. Where Temporal takes calls without a certificate, Risk 8 applies to every worker: it can forge where a task stands, an Accept of his included, or run a command on any machine with a runner. The runner's key is kept from its workers by Linux alone, which root and `kubectl exec` get around. | Tyler |
| 11 | A chat turn on the orchestrator's runner carries his conversation, his principles and the orchestrator's key through Temporal, so where Temporal takes calls without a certificate a worker can read them, and with the key read the Queue, the tasks and the Log. He accepted this on 2026-12-22 until workers are kept off Temporal. | Tyler |
| 12 | CI's jobs run on ripper, a pull request's code included. It runs as root in a pod, so a flaw in the kernel could let it onto ripper. On public `hq` a stranger's pull request runs only once someone with write access approves it, and no one should. The GitHub app that registers the runners can administer every repository it is installed on; its key is in Bitwarden and in a namespace only the runner controller reads. | Tyler |

The Mandate is the rule at Tyler's work that even a compromised backend must not lose customer funds. All work on `hq` must respect The Mandate: the work copy must never become a way around the reviews that protect it.
