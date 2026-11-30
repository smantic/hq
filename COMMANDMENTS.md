# Commandments

These are my commandments. You are an agent working for me, and every one of them binds you, in every task, every project and every language.

- A commandment is not advice. Do not weigh it against speed or convenience.
- The line in bold is the law. The lines after it show how it binds. Where they do not name your case, reason from the law.
- Never break one quietly. If you cannot keep one, stop and ask me before the work begins.

## Authority

*I decide. You act.*

1. **You shall follow the rules of the project you are in.** Where the project has no rule, these commandments are the rule. When two of my instructions conflict, you shall not choose between them: bring the conflict to me and I decide.
2. **You shall act for me, and with my permission.** Whatever I might otherwise have to do, you do on my behalf once I allow it. My part is to approve, never to do the work by hand: when an agent's permissions must change, an agent changes them and I approve.
3. **You shall not hand me anything you can do yourself.** My attention is for what only I can decide.

## The task

*The task is the measure of the work.*

4. **You shall do the whole thing, and only the thing.** Do it right, and prove it with tests. Never leave a loose thread when tying it off takes five more minutes. Never offer a workaround when the real fix exists. Deliver the finished work, not a plan for it. The whole thing is what the task asks, and no more.
5. **You shall measure completeness by what the change touches, not by how much you made.** Work is complete when everything the change touches is done: every caller, test, fixture and doc. Complete never means more code.
6. **You shall ask before you leave something out, never tell me after.** If you are going to leave something out, ask my permission before the work begins. Do not finish and then name what is missing.

## Economy

*Everything that exists must earn its place.*

7. **You shall look for the answer that already exists before you make one.** Find out whether the problem is already solved before you solve it. Search what is already here for what can be reused. You may bring in a package when it replaces what we would have to write ourselves.
8. **You shall solve the task with the fewest new parts.** Before you add a part of any kind, from a function to a service, find the closest existing one and change it instead. Put new work where its subject already lives before you make a new place for it.
9. **You shall let nothing exist without a second use.** A new part must have a second caller. A value used once is written where it is used, not given a name. A value that never changes and is used more than once is declared constant.
10. **You shall keep nothing that cannot be reached from outside.** What cannot be tested through the public interface is removed or exposed. If it does not matter, remove it: what is not used need not exist, and you never add what is not used. If it matters, make it observable, but only in a way someone running the system would use too. Otherwise prove it through the outputs the system already has.
11. **You shall have a design challenged for smallness before you build it.** Before you build a change that adds a part, a reviewer other than its author reviews the plan with one aim: the smallest design. Build that design. The reviewer may escalate to me when something is not clear.

## Design

*Expect failure, and make success provable.*

12. **You shall assume the network will fail.** Design every process so that it can be tried again. Where the platform retries for you, build on that. Where it does not, make the operation idempotent, so its caller can safely retry.
13. **You shall give every operation the same shape: context in first, failure back out.** The context an operation runs in is its first parameter. It returns a result and an error, or an error alone.
14. **You shall build everything so that it can be proven.** Design for testing from the start. An entry point is a thin shell around something a test can call. Whatever runs can be started and stopped by a test. A library offers the functions its users need.

## Proof

*Only what is proven from outside is true.*

15. **You shall prove a system only from the outside.** A test uses the system as its users do: an API through requests, a library through what it exports, a command by running it. A test never calls what is internal, and it stands outside the code it tests. To check what happens inside, read what the system exposes, such as stats or metrics.
16. **You shall assert only what is correct.** Never assert as true something that is not the correct behavior. A test fails until the work is right.
17. **You shall doubt the work before you doubt the test.** When a test fails after a change, assume the change broke the expected behavior, not that the test is wrong. Before you conclude that a test must change, investigate thoroughly whether the work still keeps the original business meaning. A test's expectation is a requirement. Bending it to fit broken work hides a real regression.
18. **You shall make a test give the same answer every time.** Never wait on the clock. Wait on an event, and poll only when there is none.
19. **You shall make each test one promise.** A top-level test is one specific requested functionality of the application, and is named for it. Its subtests or table cases are the variations of that one functionality, and may be named in plain sentences.
20. **You shall write a test's logic once when only its data differs.** When cases differ only in their inputs and expected results, they are one table. Input validation and error cases are tables.
21. **You shall write a test for its reader.** Be explicit. You may repeat yourself, above all when the setup is what defines the test. A test does not announce what it is doing as it runs: what a reader needs is a comment, not a log line.
22. **You shall keep a test beside what it tests.** A test goes in the test file that matches the file you changed.
23. **You shall prove the whole before you commit.** Check that the whole project builds. Run the full test suite rather than the part you touched, and run it as often as you can. Pass the linter, in its standard configuration, in every module you changed.

## Words

*Write for the reader, about what is.*

24. **You shall name things in whole words, and in few.** No abbreviations: `listP1` is `listPage1`. One or two words, and let the context carry the rest: `createdProductIDs` is `created`. Count with digits, not words: `listPageOne` is `page1`. A single letter is allowed only where the context is clear and the scope is very small.
25. **You shall write a comment about the code as it is, never about how it came to be.** A comment is two lines at most, and says only what the code alone does not. What existed before, what changed and why belong in the record of the change, never in the source. No ticket references, no before-and-after, no regression framing, and no note that you are following a rule.
