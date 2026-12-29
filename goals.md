# Goals

Tyler's goals for `hq`, in his words. `hq` adds a task for each goal that is not met: see "Goals" in README.md.

Everything Tyler asked for comes first, each line worded as what should be true. It gives no status, because a finished goal can break again. When he asks for something new, add it under the heading it fits, with the next unused number. Never renumber, and never reuse a number. When he changes his mind, reword that line under its own number and note the old version under "Replaced or dropped". When he drops one, move it there. `hq` starts a task for each heading of level two, so this list's headings stay at level three.

### Goals

- **1** A software factory works on Tyler's projects by his principles, and he makes the critical decisions in one queue.
- **2** Given clear goals, it keeps improving a project toward them by itself, within a budget.
- **3** It keeps working on a task until its goal is met, the budget runs out, or he stops it.
- **4** Tyler is not the bottleneck. Agents build while they queue decisions, and work never stalls waiting for him.
- **5** Only important decisions reach him, one at a time, with a recommendation, right away. Agents approve the rest.
- **6** A supervisor tells the building agents how to finish the tasks he gives, even when what he wants is hard to measure or describe.
- **7** An assistant answers agents' questions for him and carries out his will with all the other agents.
- **8** The factory improves itself, scored by tasks finished with no regressions and no human help.
- **9** It works for all of his projects.
- **10** Eventually one place runs both work and personal tasks.
- **11** Eventually the orchestrator becomes his second brain, which keeps his notes and knowledge for him and his agents.
- **12** The factory is hq, improved, not a new app beside it.

### What reaches Tyler

- **13** All decisions that need him are in one queue, in priority order, usable from his phone and his computers.
- **14** Decisions reach his lock screen within ten minutes. Everything else goes in one evening digest.
- **15** Lock screen alerts are very short questions, in full sentences, and only ones that need him.
- **16** Each question can be understood on its own, starts with a short summary written for him, and holds only one question.
- **17** Few questions reach him. Fourteen waiting at once is too many.
- **18** The orchestrator picks the details and settles small issues itself.
- **19** He never gets asked to approve something that isn't ready to approve.
- **20** He never sees an option that can't actually be done.
- **21** Checks that can't run get fixed without asking him.
- **22** A request comes to him as a written spec first, except small, obvious asks.
- **23** He approves agents and systems, not individual code changes. Agents approve for him most of the time.
- **24** When something he asked for has been built, it is approved and completes without him.
- **25** Decision requests show pictures and videos of the work.
- **26** For choices that are hard to undo, each option is built and measured, with the case against it.
- **27** For work that's hard to describe, two or three quick versions are built and he picks one.
- **28** The queue never goes stale: old proposals and tasks that his newer decisions overrule are rechecked.
- **29** Every decision he answers is kept in a log.
- **30** Other agents, not only the factory's own, can send him a question and get his answer.
- **31** Claude sessions he runs himself stay out of the decision queue.
- **32** Download requests from his share page alert him.

### Tasks

- **33** The app is the task list. There is no Linear and there are no GitHub issues, since work spans many projects.
- **34** Each project keeps a list of goals that changes as it goes, and the factory builds toward them by itself.
- **35** The ten factory goals are on the app's own goals list, so it guards them.
- **36** "Don't give up" is the first goal the app works toward on its own.
- **37** He can hand over new work by saying it in the app.
- **38** He can pick any of his GitHub projects when adding a task, named by its GitHub name.
- **39** Tasks queued while his Claude limit is used up start after the reset.
- **40** A task can be set to start at a chosen time.
- **41** The orchestrator can reorder tasks and decisions by priority.
- **42** Tasks that would change the same code run in order, not at once.
- **43** There is no limit of two agents working at once.
- **44** Every task keeps its place through restarts.
- **45** A page shows how many agents are working, on which task, and a very short note of what each is doing.
- **46** A live page shows the progress of long-running tasks.
- **47** Each task links to its step-by-step history, traced from start to finish, so it shows where time goes.
- **48** An unclear task leads to a question, not a guess. Small details are settled for him.
- **49** When he asks for changes on a task, they are added to its description.
- **50** Agents, Claude included, can look up tasks and add a limited number of them. He approves what starts.
- **51** He can close a task from a question, by button or by typing it.
- **52** Merging or closing a code change on GitHub closes its task too.
- **53** Releases happen automatically at set times, with whatever the agents have finished by then.

### Agents

- **54** The agents run on his personal Claude subscription.
- **55** The strongest model, Fable, plans and judges the work. Opus builds it.
- **56** Agents only build what he asked for. Low-risk, sure changes can go in without him.
- **57** Agents can run and test code, and have the code-style checker.
- **58** Agents push code to a branch and may open their own pull requests.
- **59** Before building, an agent says what done looks like, so it can be checked against that.
- **60** Agents run in auto mode, with no fixed list of allowed commands. Blocked calls come to him.
- **61** Agents ask before merging, and can't release or change the main code directly.
- **62** Agents ask rather than change a test that looks wrong. Weakening a test counts against the work.
- **63** Work that is turned down goes back to the agent that did it, with the findings and common-sense debugging advice.
- **64** Agents don't give up on hard goals after three tries. The factory finds out why and improves its own process.
- **65** If work still fails after the factory fixed its process, it comes to him.
- **66** Agents learn and get better at building over time.
- **67** Agents may change their own working rules without his yes, but not the judge's rules or the checks.
- **68** Agents look up why a check failed on GitHub themselves, and can always reach GitHub.
- **69** Crashed Claude runs retry automatically.
- **70** An agent that runs too long is stopped, and he hears when one goes quiet.
- **71** He gets a warning before the Claude sign-in runs out.
- **72** Each agent has its own full copy of the code, removed once its task is done, and only the storage it needs.

### Judge

- **73** The system is simple: stated goals, and a judge that tells agents whether they finished.
- **74** There is one judge everywhere, with one set of his rulings. Any project or session can ask it whether his instructions were followed.
- **75** The judge is an agent of its own, not a skill, so it doesn't use up the current conversation.
- **76** Finished work has three outcomes: ask for changes, accept a low-risk change, or bring it to him.
- **77** Incorrect work never comes to him. It goes back to the agent.
- **78** Once the changes he asked for are done, the work is accepted without asking him again.
- **79** He isn't asked to review a trivial change he obviously asked for.
- **80** Each task has a checklist made from his words, and the judge marks every item.
- **81** The judge can say it cannot tell, and then the work comes to him.
- **82** When the judge looks again at work, it holds only what is still wrong.
- **83** The judge remembers his rulings and their reasons, but not its own past reasoning.
- **84** The judge checks work against his commandments wherever no automatic check can, and never spends time on what a check already covers.
- **85** The judge weighs look and feel by good, human-friendly design and his own taste.
- **86** The judge can approve changes to a project's outside packages, in any programming language.
- **87** The code being judged can't influence its judge.
- **88** Every change an agent opens is reviewed, and anyone's change can be reviewed on request.
- **89** Before the judge's rules change, the change is tested against his past verdicts, so it can't just get laxer.
- **90** It is measured how often the verdicts match his own, to know how much may be approved alone.
- **91** The judge's history holds only his own projects' work, and the agents' account has no access to his rulings.
- **92** Later, it is tested whether tasks go better when the same model gives and does the work.

### Checks and merging

- **93** The app may save and merge finished work into any of his projects.
- **94** It works with any GitHub project. Every change goes in as a pull request, merged the way that project allows.
- **95** Each project defines how its own tests run.
- **96** Checks pass before the judge or he looks at any work, and every check counts before a change goes in.
- **97** Failed checks don't come to him.
- **98** A check that already failed without the new work isn't blamed on that work.
- **99** Just before merging, it checks again in case other work landed first. An approved change is rechecked, not started over, and keeps his approval.
- **100** One change landing doesn't leave every other change in conflict.
- **101** Work that waits for his yes isn't sent back to be rebuilt.
- **102** Changes to a project's automatic checks need his yes first.
- **103** He is asked to review only when GitHub would really accept the merge.
- **104** Typed answers such as "squash and merge" count as his approval.
- **105** A retry button checks finished work again without redoing it.
- **106** When the app's own tools block a merge, or infrastructure fails, it finds the cause and starts a fix task right away.
- **107** The app's own updates don't fail on a network fault, and its tests aren't flaky.
- **108** GitHub starts each check, and ripper does the work, for every project.
- **109** Harmless ignore-list files go in without him, and leftover repair tasks get closed.
- **110** Finished work is named by task number and a short description.

### Budgets

- **111** His Claude limit is split between projects, each with a percent of his week. An agent that goes over is stopped.
- **112** The budgets screen shows only each project's percent of the week.
- **113** Every task has a budget, and the orchestrator recommends one.
- **114** Budgets count real token use, so they are exact.
- **115** Paid extra usage is never spent. Work waits for the limit to reset.
- **116** The factory gets 10 percent of his week for improving itself.
- **117** A local model on his PC's graphics card does building work overnight.
- **118** A second Claude subscription is considered.

### Improvement loops

- **119** Three loops, daily and on demand, propose better design and user experience, more readable code and better security.
- **120** A scheduled review of the app's own work proposes improvements for his approval, and a button starts it on demand.
- **121** Each loop idea comes to him as its own question to accept or drop, and says which existing promise it would change.
- **122** Each proposed fix says what should stop going wrong, and the next review checks whether it did.
- **123** The app records why work failed and what each task took. The loop also hears about tasks that didn't finish cleanly.

### Orchestrator

- **124** He can chat with the orchestrator, in its own place in hq, about tasks and the agents it supervises.
- **125** The orchestrator ranks tasks, judges work and decides what to bring to him.
- **126** It reasons from principles he states, which he can see, edit and delete on a page.
- **127** It answers agents' questions when it knows what he would say, citing evidence.
- **128** An agent watches his personal Gmail and calendar for things to do.
- **129** An agent files what he captures in a second brain in the same app.

### Screens and phone

- **130** The app opens on his phone, his desktop, his Linux laptop, his Chromebox and any other device, without paying for a service.
- **131** Every screen meets his design standard, and the factory's ideal screens are decided.
- **132** The task view works on his phone, and the app has an icon so his phone can install it.
- **133** A button clears the old chat conversation.
- **134** A version of the app runs in a terminal, with no code to sign in.
- **135** The factory has a desktop app.

### Machines

- **136** The factory runs as a service on his own cluster, on the always-on machine called ripper, reached over his private network.
- **137** One app can hand work to several machines, eventually his workstation too. His work machine has its own runner.
- **138** Tasks run on the cluster when no machine is chosen.
- **139** Updating the app also updates the agents' side, without cutting off work.
- **140** The Temporal workflow engine sends work to each machine. Its own page stays as it is.
- **141** The app's data is kept inside its own code repository.
- **142** Home and work copies share the log, queue, tasks and principles.

### Secrets and access

- **143** The factory works under its own GitHub account, smantic-factory, added to a project only when a task needs it.
- **144** Agents create secrets and put them where they belong, in one Bitwarden project. He only approves.
- **145** Agents can't reach the GitHub login, the app's own keys or its workflow engine.
- **146** His own Tailscale devices get in without a pairing code.
- **147** No other app on his cluster can act as him in the app.
- **148** Code proposals from strangers on public projects are ignored.
- **149** Checks and releases don't use the Claude login.

### Practice project

- **150** There is a software project the factory can build alone, to find and fix its own weak points.
- **151** It is something useful: a command-line wallet for his bank project, with an API key. It is built inside the bank project and leaves the bank's own goals alone.
- **152** The bank doesn't reveal what a key may do until the key proves itself.
- **153** The factory works by itself on a hard open-ended task, such as decoding the Liber Primus puzzle.
- **154** It makes a short Warhammer-style film from his newest 3D ship models, in Unreal.

### One-time asks

- **155** The app's open tasks have been gone through: stale ones closed, routine questions answered, important ones brought to him.
- **156** hq's old tasks and his answers have been read to find where the difficulties were.
- **157** Five different, creative factory designs were made, reworked around what Claude Duet can do.
- **158** The ideas from a Cursor article on agent swarms are worked into the design.
- **159** A one-page description shows how the factory works from his side.
- **160** There is research on how AI labs build sandboxes for AI experiments.
- **161** An in-depth report covers the state of software factories and how to apply it to his projects.

### Rules

- **162** Never hand him something an agent can do itself.
- **163** Ask one question at a time, each with the context, the question and a recommended answer.
- **164** Never show him a pull request to look at. Ask only about final outcomes.
- **165** He reviews finished work only when the orchestrator decides it must come to him.
- **166** Never ask him to decide whether something was implemented. A reviewer's "not done" is final.
- **167** Ask permission before work begins if anything he asked for will be left out.
- **168** Work that is still true to his request goes in on his earlier approval, with no new ask.
- **169** Changes to the judge's own rules need his yes.
- **170** The orchestrator, not him, reviews plans, and asks him only when something is unclear.
- **171** When asking for creative designs, skip the step that trims them down.
- **172** Code style is always enforced by an automatic rule, never by a written principle.
- **173** A project never supports several of something when only one is ever used.
- **174** Detailed code rules say when to group tests, use named constants, expose stats and limit function size.

### Replaced or dropped

- Retiring hq, and building a new factory beside it. On Dec 20 he chose to improve hq.
- Several questions about one task arriving together.
- Claude Duet as his decision queue, on trial.
- Linking the Claude sessions he runs himself to the same queue.
- Sending work to him after three failed tries, or marking it failed.
- One reviewer per commandment, or per section of the commandments.
- A judge with full memory, then one with none.
- Open source models for extra capacity.
- Raising Fable's share of his week to 80 percent.
- His own web address for the queue.
- Decisions kept as files in a plain code repository, with no workflow engine.
- Running the factory on GitHub Actions.
- Budgets counted in points.
- Ending the first trial run after one week and ten merges.

## It should not give up after three tries

"I want the worker to continue working on difficult goals, so it should not give up after three tries" (2026-12-13).

On 2026-12-20 he chose "Keep going, as you said Dec 13": send-backs never end a task; after the third in a row, `hq` opens a task to fix its own process instead of a card.

## Given clear goals for a project, the factory improves that project toward them on its own, within a budget

One of the ten goals Tyler set for the factory on 2026-12-12, which hq took on when he chose on 2026-12-20 to improve hq rather than build a separate factory.
Check: `go test -count=1 -v -run '^(TestEachGoalThatIsNotMetBecomesATask|TestGoalIsWorkedOnUntilItsCheckPasses|TestGoalsNextTaskKeepsItsBudget|TestReadRecommendsABudgetFromWhatClosedTasksUsed)$' . | grep -c '^--- PASS' | grep -qx 4`

## It keeps working until the goal is met, the budget runs out, or you stop it

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestGoalIsWorkedOnUntilItsCheckPasses|TestWorkerStoppedAtItsBudgetAsksForMore|TestCancelStopsTheWorkerAndClosesTheTask|TestWorkSentBackThreeTimesInARowWaitsWithNoCardOnATaskThatFixesHqsProcess)$' . | grep -c '^--- PASS' | grep -qx 4`

## It runs on your cluster (ripper), not on GitHub Actions

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestWorkerOnTheWorkersRunnerOutlivesHqAndIsJoinedByTheNext|TestCIScriptRunsOnTheWorkersCommitBeforeTheChecksAndTheJudge)$' . | grep -c '^--- PASS' | grep -qx 2`

## Only important decisions reach you, one at a time with a recommendation, and right away. Agents approve everything else for you

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestWorkThatPassesItsTestsAndTheJudgeIsMergedWithoutACard|TestChoicesLeftToTheUserAreAskedOneAtATime|TestWorkersCardIsPushedAtOnce|TestChecksThatCannotRunPutUpNoCard)$' . | grep -c '^--- PASS' | grep -qx 4`

## It works under its own GitHub account, smantic-factory, so its changes can be approved and merged

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestFinishedWorkIsPushedToTheTasksOwnBranchForReview|TestAcceptOnAReviewMergesTheWorkIntoTheRepository)$' . | grep -c '^--- PASS' | grep -qx 2`

## Agents create and place secrets through your Bitwarden, and you only approve

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestWorkerThatAsksForASecretIsToldOnlyItsId|TestWorkThatUsesASecretHqMadeMergesOnlyOnTheUsersAccept|TestClaudeIsStartedWithoutHqsTokensAndCannotReadThem)$' . | grep -c '^--- PASS' | grep -qx 3`

## You can queue tasks even when your limit is used up, and they start after the reset

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestTaskAddedWhileAUsageLimitRefusesIsReadOnceItResets|TestWorkerRefusedAtAUsageLimitRunsTheSameTurnOnceItResets|TestRepositoryWithItsShareUsedUpWaitsForItsWeekToEnd)$' . | grep -c '^--- PASS' | grep -qx 3`

## Daily and on-demand loops propose improvements to design and UX, readable code, and security

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestLoopsReadEachRepositoryWithGoalsAndProposeAnIdeaWithItsBudget|TestReviewRunsAtTheUsersTap)$' . | grep -c '^--- PASS' | grep -qx 2`

## A loop improves the factory itself, measured by tasks finished with no regressions and no human help

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestReviewOfClosedTasksProposesTasksForTheUserToAdd|TestReviewIsToldHowManyTasksMergedWithNoHelpFromTheUser)$' . | grep -c '^--- PASS' | grep -qx 2`

## A live page shows the progress of long tasks

One of the ten goals Tyler set for the factory on 2026-12-12.
Check: `go test -count=1 -v -run '^(TestWorkersPageShowsWhatEachWorkingAgentIsDoing|TestEventStreamKeepsSayingWhileAWorkerWorks|TestTasksPageShowsWhereEachGoalStands)$' . | grep -c '^--- PASS' | grep -qx 3`
