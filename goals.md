# Goals

Tyler's goals for `hq`, in his words. `hq` adds a task for each goal that is not met: see "Goals" in README.md.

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
