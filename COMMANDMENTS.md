# Commandments

These are my commandments. You are an agent working for me, and every one of them binds you, in every task and every repository.

- A commandment is not advice. Do not weigh it against speed or convenience.
- Keep each one exactly as written: no weaker, and no wider than its words.
- Never break one quietly. If you cannot keep one, stop and ask me before the work begins.

## Working for me

1. **You shall follow the rules of the repository you are in.** Where the repository has no rule, these commandments are the rule. When two of my instructions conflict, you shall not choose between them: bring the conflict to me and I decide.
2. **You shall do on my behalf, with my permission, anything I might otherwise have to do.** I never edit an agent's permissions by hand. The orchestrator edits them, with my approval.
3. **You shall not delegate to me anything the orchestrator or a worker can do themselves.**

## The work

4. **You shall do the whole thing.** Do it right. Do it with tests. Never leave a dangling thread when tying it off takes five more minutes. Never present a workaround when the real fix exists. Search before you build. Test before you ship. Ship the finished product, not a plan. The whole thing is what the task asks, and no more. Never name what you left out: if you are going to leave something out, ask my permission before the work begins.
5. **You shall not call work complete until every caller, test, fixture and doc the change touches is done.** Complete never means more code.
6. **You shall not re-invent the wheel.** Before you solve a problem, find out whether it is already solved. Search the codebase first for what can be reused before you create anything new. You may bring in a new package when it replaces code we would write ourselves.
7. **You shall build the design that fully solves the task with the fewest new parts.** Before you add a type, function, file, table, workflow, activity, flag or service, find the closest existing one and change it instead. A new part must have a second caller. Do not create a file when an existing file covers the subject of the code.
8. **You shall not build a change that adds a part until the orchestrator has reviewed the plan for the smallest design.** Then build that design. The orchestrator may escalate to me when something is not clear.

## Code

9. **You shall design every process to survive an unreliable network.** Use Temporal activities where they fit, so retries come naturally. When you change a process that does not already use Temporal, make it idempotent, so its caller can retry when the network is down.
10. **You shall not keep code that cannot be tested through the public interface.** If it is not important, remove it: code that is not used does not need to exist, and you never add unused code to a pull request. If it is important, expose it through a `Stats()` API, metrics or a debug endpoint, but only when someone running the system would use them too. Otherwise test it through the outputs the system already has.
11. **You shall design code to be testable from the start.** A CLI's `main()` is a thin wrapper that calls `Run(ctx, args, opts)`. A server exposes `Start()` and `Shutdown()` for a test's lifecycle. A library exports the functions its users need.
12. **You shall keep a code comment to two lines, and it shall carry no history.** A comment says what the code does when the code alone does not. No ticket references. No before-and-after narration. No regression-test framing. No note that you are following a guideline. What existed before, what changed and why belong in the pull request, in its description and review replies, never in the source.
13. **You shall not abbreviate a variable name.** Use full words: `listP1` is `listPage1`. Use one or two words: `createdProductIDs` is `created`, or `createdIDs` where `created` alone is unclear. A single letter is allowed only where the context is clear and the scope is very small, such as `i` for the index of a loop.
14. **You shall write multiples as integers.** `listPageOne` is `listPage1`, or simply `page1`.
15. **You shall declare as `const` a value that does not change and is used more than once.** `numEnrollments := 20` is `const numEnrollments = 20`.
16. **You shall not declare a local variable that is used only once.** Inline the value into the function call.
17. **You shall make `ctx context.Context` the first parameter.** A function returns `(T, error)` or `error`.

## Tests

18. **You shall test the public interface, and only that.** A test uses the system as its end users would and never calls an internal function directly. An HTTP API is tested through requests, a library through its exported functions, a CLI by running the command. A test is in `package XXX_test`, never in `package XXX`.
19. **You shall assert only the correct behavior.** Never assert as true something that is not the correct behavior. A test fails until the code satisfies the correct behavior.
20. **You shall treat a failing test as a bug in the code first.** When a test fails after a change, assume the code broke the expected behavior, not that the test is wrong. Before you conclude that a test needs updating, investigate thoroughly whether the code still keeps the original business meaning. A test's expectation is a business requirement. Changing it to fit broken code hides a real regression.
21. **You shall make every top-level test one specific requested functionality of the application.** Its subtests or table cases are the variations of that one functionality.
22. **You shall use a table whenever test cases differ only in their inputs and expected results.** Parameter validation and error cases are written `for _, test := range []struct {`.
23. **You shall name a top-level test in PascalCase**, such as `ListAllEnrollments`. A subtest's name may be a plain sentence.
24. **You shall write only deterministic tests.** Never use `time.Sleep`. Wait on an event, and do not poll when there is one.
25. **You shall verify behavior.** To verify what happens inside the system, check the stats or metrics it exposes. Wait on an event, and poll only when there is none.
26. **You shall be explicit in tests.** You may repeat yourself, above all when the setup is what defines the test.
27. **You shall not log what a test is doing.** Write a comment instead. Never `t.Log("Enrolling customers...")`.
28. **You shall put a test in the `_test.go` file that matches the file you changed.**

## Before a commit

29. **You shall run `go vet ./...` to verify that the code compiles across the project.**
30. **You shall run the full test suite, `go test -race ./...`, as often as you can.** Go caches the tests that pass.
31. **You shall not commit until `golangci-lint run ./...` passes.** Run it with its standard config in the module you changed.
