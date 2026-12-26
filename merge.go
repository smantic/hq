package hq

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// The end of a test run holds its failures; the whole of it would bury the card.
	outputLimit = 2000
	// None started by this time means none will start unasked, so hq closes and reopens the pull request to start them,
	// and again after as long once more.
	startWait = 30 * time.Second
	// Checks that could not run, pending or never started, are run again this many times before hq gives up on them.
	rechecks = 2
	// GitHub says whether a pull request merges within seconds of a push. Past this many asks, the merge itself finds out.
	unknownLimit = 10
	// ciScript is the script that runs a repository's CI. hq runs it on the worker's commit before GitHub's checks.
	ciScript = ".github/scripts/ci"

	// screensScript draws a repository's pages into the folder it is given, one picture a screen, and fails when a page
	// does not work on a phone or for everyone. A change whose pictures differ shows on the pages.
	screensScript = ".github/scripts/screens"
	// The judge is shown at most this many parts of pages that changed, each picture within what Claude reads.
	picturesLimit = 10
	pictureBytes  = 512 << 10
	pictureSide   = 2000
	// The user grades this many changes that show before the judge decides them alone, once enough of their last grades
	// agree with it. After that, the next one to show after this many merges by the judge alone is theirs again.
	gradesNeeded = 10
	agreesNeeded = 9
	spotChecked  = 10
	// The judge would have done this with a change the user graded. The Log shows it once they answer.
	wouldMerge    = "The judge would have merged it. "
	wouldSendBack = "The judge would have sent it back to the worker. "
	gradeNote     = "Not merged: this change shows on the repository's pages. " +
		"Grade it from the pictures, before and after: Accept merges it, and your own words send it back to the worker. " +
		"The judge has given its verdict, which the Log shows once you answer, " +
		"and it decides changes like this alone once it agrees with your grades."
	// driveAsk ends the prompt of the agent that uses a change before the judge reads it again.
	driveAsk   = "Use the change as the user would, and report what you saw.\n"
	driveRules = "You test-drive one change for hq, the user's task list, " +
		"in a copy of the repository made for you alone. " +
		"Start the app with sample data, the way the repository's " + screensScript + " starts it to draw its pages. " +
		"Use what the change touches as the user would: tap each answer on each card and form it changes, " +
		"check that each answer does what it says and is one that works now, send each form empty and with wrong input, " +
		"and load each page it changes while the app's server is down. " +
		"Save a picture of each problem you find, as PNG, in " + scratch + "/drive in this directory. " +
		"In report, say in short plain sentences what you did and what you saw, each problem first. " +
		"You approve and merge nothing, and change no file outside this directory."
	driveSchema = `{"type":"object","properties":{"report":{"type":"string"}},"required":["report"]}`
	// A drive gets at most this many dollars, and this long.
	driveDollars = 2.0
	driveTimeout = 15 * time.Minute

	judgeSchema = `{"type":"object","properties":{"meets":{"type":"boolean"},"nothing_extra":{"type":"boolean"},` +
		`"low_risk":{"type":"boolean"},"certain":{"type":"boolean"},"why":{"type":"string"},"drive":{"type":"boolean"},` +
		`"criteria":{"type":"array","items":{"type":"object","properties":{"criterion":{"type":"string"},` +
		`"met":{"type":"boolean"}},"required":["criterion","met"]}}},` +
		`"required":["meets","nothing_extra","low_risk","certain","why","criteria"]}`
)

// land checks accepted work and merges it, again while the repository's branch keeps moving under it. It closes the
// task, sends work its worker can put right back to it, or leaves the work to the user.
func (j *job) land(ctx context.Context, asked entry) (position, error) {
	merging := merge{job: j, asked: asked, link: j.at.Link}
	j.at.Waits = ""
	// Note is why the orchestrator or the merge stopped short.
	for number := 1; ; number++ {
		merging.moved, j.at.Cause, j.at.Verdict, j.at.Recommend = false, "", "", ""
		j.at.Note = merging.pass(ctx)
		// Another merge that landed while this work was checked is no fault of the work's: it is checked again on top of it.
		if !merging.moved || number == unattended {
			break
		}
	}
	if j.at.Note == "" {
		// A close that cannot be stored leaves the task open; its worker is asked again at the next start.
		// A task marked done needs its worktree no more. Its branch stays, as the record of what the merge brought in.
		if j.site.settle(j.task.ID, accept, j.at.By) == nil {
			_, _ = j.limited(context.WithoutCancel(ctx), gitTimeout, j.task.Machine, "", "", "rm", "-rf", j.tree)
			// What merged may meet a goal, or change the goals, so they are read again. Goals are kept on hq's machine only.
			if j.task.Machine == "" {
				j.site.workers.Go(func() { j.site.round(j.site.ctx, j.task.Dir) })
			}
		}
		return position{Done: true}, nil
	}
	asked.Subject, asked.Answer, asked.Answered, asked.By, asked.Cause =
		j.subject(j.at.Shown, j.at.Checks, merging.link), "Sent back to the worker. "+j.at.Note, time.Now().UTC(),
		orchestrator, j.at.Cause
	// Checks that could not run put up no card: work not to blame waits with none on a task to fix CI or hq. Other work
	// goes back to its worker however often in a row, so only the budget it runs out of reaches the user.
	stall := j.at.Cause == stalled
	if stall && !merging.back && ctx.Err() == nil {
		j.unblock(ctx, j.at.Note, true)
		asked.Answer = "Waiting, with no card, on a task to fix CI or hq. " + j.at.Note
		if j.at.Waits != "" && write(j.site.asks, asked) == nil {
			j.at.Phase, j.at.Broken = waiting, merging.head
			return j.at, nil
		}
		asked.Answer = "Sent back to the worker. " + j.at.Note
		merging.back, merging.red = true, true
	}
	// What a turn a usage limit refused would have decided is decided once the limit resets.
	if !j.refused.IsZero() {
		return j.at, nil
	}
	// Work the worker can put right goes back to it without a card, a few times and never unlogged. Then the user sees it.
	if merging.own != "" && j.at.By == orchestrator && !merging.back {
		j.unblock(ctx, merging.own, false)
	}
	// A conflict and checks that could not run are no fault of the work's, so they do not count toward the three.
	streak := j.at.Streak
	if j.at.Cause != conflicted && !stall {
		streak++
	}
	// Work sent back three times in a row waits, with no card, on a task that fixes hq's process, then goes back again.
	capped := j.at.Streak == unattended && streak > unattended
	if merging.back && (j.at.By != device || merging.red) && capped {
		j.at.Turn = sentBack + j.at.Note + debugging[j.at.Cause]
		j.unblock(ctx, j.at.Note, true)
	}
	if j.at.By == device && !merging.red || !merging.back || capped || ctx.Err() != nil ||
		write(j.site.asks, asked) != nil {
		return j.leave(ctx, merging.link)
	}
	j.site.amend(j.task.ID, func(stored *entry) { stored.Sent++ })
	// The user's own Accept, tapped or typed, was for the work as it stood. What the worker puts right is settled anew.
	if j.at.By == device {
		j.at.Merge = ""
	}
	return position{
		Turn: sentBack + j.at.Note + debugging[j.at.Cause], Streak: streak,
		Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since, Accepted: j.at.Accepted, Conflicts: j.at.Conflicts,
		Merge: j.at.Merge,
	}, nil
}

// merge is accepted work on its way into the repository's branch: what its passes find and what the last one left.
type merge struct {
	*job
	// asked is the log entry of the orchestrator's acceptance, and link the pull request's address.
	asked entry
	link  string
	// The commits a pass works between, and where it pushes when origin is not GitHub.
	branch, target, head, before, tip string
	pushing                           bool
	// moved is set when the repository's branch moved while a pass checked the work.
	moved bool
	// back is set when the reason the work did not land is one its worker can put right. red is set when that reason is
	// the pull request's checks, a conflict or files left uncommitted, which go back to the worker even from a user's tap.
	back, red bool
	// accepted is set when the user's Accept is for the worker's files this pass merges. Only then does it stand through
	// a conflict, and push hidden files.
	accepted bool
	// own is set when one of hq's own tools stopped the merge: what hq wrote of it and what the tool said, never the
	// worker's text.
	own string
	// judged is the digest of the diff the judge passed, and reason what it said of it. held is set when the work
	// merges only with the user, so the judge's verdict never acts alone.
	judged, reason string
	held           bool
	// resolved is how the worker resolved the conflicts after the user's Accept, the diff the judge then reads, and
	// touched the files that resolution changed.
	resolved string
	touched  []string
	// ran is what the card says of hq's run of the repository's CI script on the worker's commit.
	ran string
	// drawn is set when the repository's screens script drew what would land, and changed names each picture of it that
	// differs from the branch's. driven is the digest of the diff a test drive used, and drove what it reported.
	drawn         bool
	changed       []string
	driven, drove string
	// idle is the runs GitHub did not start, as when the account's payments failed, and down its words for why.
	idle []string
	down string
}

// pass checks the work once against the repository's branch as it is now, and lands it. It returns why the work did
// not land, or nothing when it has.
func (m *merge) pass(ctx context.Context) string {
	// A step given out again after its merge finds the work on GitHub's branch already. Merging it again would find
	// nothing.
	if m.hosted != "" && strings.HasPrefix(m.pull(ctx), "MERGED ") {
		return ""
	}
	note := m.locate(ctx)
	if note != "" {
		return note
	}
	// The user's Accept is for the worker's files their card was made from. A commit since that changes them is checked
	// as other work is, and put to them on a new card.
	tree, err := m.git(ctx, m.task.Dir, "rev-parse", m.before+"^{tree}")
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	m.accepted = m.at.By == device && tree == m.at.Tree
	m.at.Tree = tree
	// The repository's branch goes into the work first, so what is listed, tested and judged is what lands.
	shown := m.at.Shown
	note = m.combine(ctx)
	if note != "" {
		return note
	}
	// Work that changes nothing has nothing to test or merge. The user's Accept closes its task as it is.
	if m.at.Shown == "" {
		if m.at.By == orchestrator {
			m.at.Cause = heldByRule
			return "Not merged: the work changes nothing, so there is nothing to merge. Accept closes the task as it is."
		}
		return ""
	}
	// Each check runs before the judge, so work left to the user is work GitHub would merge. The worker's commit is the
	// same on every pass, so its CI script runs until it has passed once.
	if m.ran == "" {
		m.at.Checks = ""
		note = m.script(ctx)
		if note != "" {
			return note
		}
	}
	if m.hosted != "" {
		// Once the branch has moved past the work, the pull request holds hq's merge of it: GitHub merges without the
		// merge drivers in .gitattributes, and runs no checks on a pull request it finds conflicting.
		note = m.checks(ctx, m.tip)
		if note != "" {
			return note
		}
	}
	note = m.stale(shown)
	if note != "" {
		return note
	}
	if m.at.By == orchestrator {
		note = m.vet(ctx)
		if note != "" {
			return note
		}
	}
	// GitHub merges only by a method the repository allows: a merge commit first, then a squash, then a rebase.
	var method string
	if m.hosted != "" {
		method, note = m.method(ctx)
		if note != "" {
			return note
		}
	}
	if m.at.By == orchestrator {
		m.asked.Subject, m.asked.Answer, m.asked.Answered, m.asked.By =
			m.subject(m.at.Shown, m.at.Checks, m.link, m.at.Unpushed, m.reason), accept, time.Now().UTC(), orchestrator
		// A merge that cannot be logged is not made: every decision made for the user must be one they can read.
		err := write(m.site.asks, m.asked)
		if err != nil {
			m.at.Cause = toolFailed
			return "Not merged: " + err.Error()
		}
	}
	if m.hosted == "" {
		return m.forward(ctx)
	}
	return m.finish(ctx, method)
}

// finish merges the pull request on GitHub by method. It returns why GitHub did not merge it.
func (m *merge) finish(ctx context.Context, method string) string {
	// The merge names the commit the checks passed on, so one the worker pushed since is not merged unchecked. It is
	// never cut off by a cancel.
	merging := []string{"pr", "merge", m.label, method, "--match-head-commit", m.tip}
	// GitHub titles a squash of several commits with the pull request's title, the task's id. The worker's first commit
	// names the change instead, as it does when it is the only one.
	titles, _ := m.git(ctx, m.task.Dir, "log", "--no-merges", "--reverse", "--format=%s", m.head+".."+m.before)
	if title, _, _ := strings.Cut(titles, "\n"); method == squash && title != "" {
		if m.task.Pull != 0 {
			title += " (#" + strconv.Itoa(m.task.Pull) + ")"
		}
		merging = append(merging, "--subject", title)
	}
	printed, err := m.gh(context.WithoutCancel(ctx), gitTimeout, "", merging...)
	if err != nil && !strings.HasPrefix(m.pull(ctx), "MERGED ") {
		if m.at.By == orchestrator {
			_ = os.Remove(filepath.Join(m.site.asks, m.asked.ID+".md"))
		}
		said := err.Error() + "\n" + printed
		// GitHub merges without the repository's own merge drivers, onto its branch as it is by then. hq merges that
		// branch in again: what then clashes goes to the worker, and a clean merge is pushed, checked and merged.
		if strings.Contains(said, "cannot be cleanly created") || strings.Contains(said, "has merge conflicts") ||
			strings.Contains(said, "not up to date with the base branch") {
			m.moved, m.at.Cause = true, conflicted
			return "Not merged: GitHub still says the pull request conflicts with the repository's branch, after hq merged " +
				"that branch into the work " + strconv.Itoa(unattended) + " times without a conflict.\n" + said
		}
		m.at.Cause = mergeRefused
		return "Not merged: GitHub refused to merge the pull request.\n" +
			"Its reason is not a conflict, so a worker cannot put it right. GitHub said:\n" + said
	}
	return ""
}

// stale is why the user's Accept does not stand, when what they accepted has changed since their card: the worker's
// files, or the list of files that would land, which moves with the repository's branch.
func (m *merge) stale(shown string) string {
	switch {
	case m.at.By != device:
		return ""
	case !m.accepted:
		m.at.Cause = movedOn
		return "Not merged: the work has changed since this card was made. Accept again if it is right."
	case m.at.Shown != shown:
		m.at.Cause = movedOn
		return "Not merged: what would land has changed since this card was made. Accept again if the list above is right."
	}
	return ""
}

// vet is the orchestrator's check of work before it merges without the user. It returns why the work may not merge.
func (m *merge) vet(ctx context.Context) string {
	note := m.resolution(ctx)
	// The rules hold back work hq cannot vouch for, and the user's word to merge is on the card.
	if note == "" && m.at.Merge == "" {
		note = m.rules(ctx)
	}
	if note != "" {
		return note
	}
	// Work that merges only with the user is drawn and judged all the same, so it reaches them only once the judge
	// passed it, with Accept marked as the judge's pick.
	held := m.reserved(ctx)
	if m.at.Cause == toolFailed {
		return held
	}
	m.held = held != ""
	note = m.look(ctx)
	if note == "" {
		note = m.judge(ctx)
	}
	if note != "" || !m.held {
		return note
	}
	m.at.Cause, m.at.Recommend = heldByRule, accept
	if m.reason != "" {
		held += "\n\nThe judge found nothing that should keep it out. " + m.reason
	}
	return held
}

// method is gh's flag for the merge method the user named, if the repository on GitHub allows it, or else the first
// one it allows. It returns why there is none.
func (m *merge) method(ctx context.Context) (string, string) {
	allowed, err := m.limited(
		ctx, gitTimeout, m.task.Machine, m.task.Dir, "", "gh", "repo", "view", m.hosted,
		"--json", "mergeCommitAllowed,squashMergeAllowed,rebaseMergeAllowed",
		"--jq", `[.mergeCommitAllowed, .squashMergeAllowed, .rebaseMergeAllowed] | map(tostring) | join(" ")`,
	)
	flags, said := []string{"--merge", squash, "--rebase"}, strings.Fields(allowed)
	for _, flag := range append([]string{m.at.Merge}, flags...) {
		index := slices.Index(flags, flag)
		if err == nil && index >= 0 && index < len(said) && said[index] == "true" {
			return flag, ""
		}
	}
	if err != nil {
		allowed += "\n" + err.Error()
	}
	m.at.Cause = toolFailed
	m.own = "hq could not read which merge methods the repository allows: " + strings.TrimSpace(allowed)
	return "", "Not merged: " + m.own
}

// locate finds the two ends of the merge: the repository's branch, with the checkout brought level with origin when
// that is not GitHub, and the worker's own commit. It returns why the work cannot be merged between them.
func (m *merge) locate(ctx context.Context) string {
	// Work left uncommitted would stay behind. No answer of the user's can merge it, so it goes back to the worker.
	dirty, err := m.worked(ctx, "status", "--porcelain")
	if err == nil && dirty != "" {
		err, m.back, m.red = errors.New("the worker left files uncommitted:\n"+dirty), true, true
	}
	// A checkout that is on no branch, as in the middle of a rebase, has nowhere for the work to go.
	var detached error
	m.branch, detached = m.git(ctx, m.task.Dir, "symbolic-ref", "-q", "HEAD")
	if detached != nil {
		detached = errors.New("the repository is not on a branch")
	}
	// Work for a repository with an origin lands there too, so the checkout is first brought level with origin's branch.
	// One that holds more lands the work in the checkout alone: commits the user has not pushed are theirs to publish.
	m.target, m.pushing = "", false
	if err == nil && detached == nil && m.hosted == "" {
		m.target, _ = m.git(ctx, m.task.Dir, "remote", "get-url", "--push", origin)
		_, unread := m.git(ctx, m.task.Dir, "fetch", m.target, m.branch)
		if m.target != "" && unread == nil {
			theirs, _ := m.git(ctx, m.task.Dir, "rev-parse", "FETCH_HEAD")
			_, _ = m.git(context.WithoutCancel(ctx), m.task.Dir, "merge", "--ff-only", "--no-overwrite-ignore", theirs)
			level, _ := m.git(ctx, m.task.Dir, "rev-parse", "HEAD")
			m.pushing = level == theirs
		}
	}
	var lost error
	m.head, lost = m.git(ctx, m.task.Dir, "rev-parse", "HEAD")
	// Work for GitHub lands on origin's branch, so that is what goes into it, as origin has it now.
	if m.hosted != "" && detached == nil {
		_, unfetched := m.git(ctx, m.task.Dir, "fetch", "-q", origin)
		m.head, lost = m.git(
			ctx, m.task.Dir, "rev-parse", "refs/remotes/origin/"+strings.TrimPrefix(m.branch, "refs/heads/"),
		)
		lost = errors.Join(unfetched, lost)
	}
	var gone error
	m.before, gone = m.fetch(ctx)
	err = errors.Join(err, detached, lost, gone)
	if err == nil {
		return ""
	}
	// Only git failing to read the repository's branch is hq's own. Files the worker left, a checkout on no branch,
	// and a clone of the worker's that cannot be read, whose errors can carry text the worker chose, are not.
	if lost != nil && detached == nil {
		m.own = "hq could not read the repository's branch: " + lost.Error()
	}
	switch {
	case dirty != "":
		m.at.Cause = leftUncommitted
	case m.own != "" || gone != nil:
		m.at.Cause = toolFailed
	default:
		m.at.Cause = movedOn
	}
	return "Not merged: " + err.Error()
}

// combine merges the repository's branch into the work and lists what would land. A conflict is left open in the
// worktree for the worker to resolve.
func (m *merge) combine(ctx context.Context) string {
	var clashing string
	var err error
	m.tip, clashing, err = m.merged(ctx, m.before, m.head)
	switch {
	// A conflict is left open for the worker, which knows what its change is for. Its commit ends the merge.
	case clashing != "":
		err = m.replay(ctx, m.head)
		if err != nil {
			m.at.Cause = toolFailed
			return "Not merged: the repository's branch changed the same lines as the work, " +
				"and hq could not leave the merge open in the worktree: " + err.Error()
		}
		m.back, m.red = true, true
		m.at.Cause = conflicted
		// The user's Accept stands while the worker resolves this, and any conflict after it, alone.
		if m.accepted {
			m.at.Accepted, m.at.Conflicts = m.before, nil
		}
		if m.at.Accepted != "" {
			m.at.Conflicts = append(m.at.Conflicts, strings.Split(clashing, "\n")...)
		}
		return "Not merged: the repository's branch changed the same lines as the work. " + clashed(clashing)
	case err != nil:
		m.at.Cause = conflicted
		return "Not merged: the repository's branch does not merge into the work.\n" + err.Error()
	}
	stat, err := m.git(ctx, m.task.Dir, "diff", "--stat", m.head, m.tip)
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	m.at.Shown = stat
	return ""
}

// resolution reads how the worker resolved the conflicts hq sent the user's accepted work back for: the diff from git's
// merge of that work, each conflict marked, to what would land. It returns why the user is asked again instead.
func (m *merge) resolution(ctx context.Context) string {
	m.resolved, m.touched = "", nil
	if m.at.Accepted == "" {
		return ""
	}
	marked, _, err := m.merged(ctx, m.at.Accepted, m.head)
	changed := ""
	if err == nil {
		changed, err = m.git(ctx, m.task.Dir, "diff", "--name-only", "--no-renames", "-z", marked, m.tip)
	}
	if err == nil {
		m.resolved, err = m.git(ctx, m.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", marked, m.tip)
	}
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: hq could not read how the worker resolved the conflict: " + err.Error()
	}
	extra := ""
	for _, path := range strings.Split(changed, "\x00") {
		if path != "" {
			m.touched = append(m.touched, path)
		}
		if path != "" && !slices.Contains(m.at.Conflicts, path) {
			extra += "\n" + path
		}
	}
	if extra != "" {
		m.at.Cause = heldByRule
		return "Not merged: you accepted this work, and hq sent it back for a conflict. " +
			"Since then the worker also changed files that did not conflict, so it needs your Accept again:" + extra
	}
	return ""
}

// rules is why hq cannot vouch for this work, so it does not judge it: where the work is, that what the user asked is
// gone, or that no test checks it.
func (m *merge) rules(ctx context.Context) string {
	// The rule below reads the principles folder on hq's own disk, which says nothing of a repository elsewhere.
	if m.task.Machine != "" {
		m.at.Cause = heldByRule
		return "Not merged: this work is on " + m.task.Machine +
			", where hq cannot yet check a change against your principles folder, so it merges only with you."
	}
	// The user's own Accept, which the worker's resolution of a conflict keeps, settles what they asked for.
	if m.wrote == "" && m.at.Accepted == "" {
		m.at.Cause = heldByRule
		return "Not merged: the message this task was made from is gone, so nothing shows what you asked for."
	}
	// Only tests are evidence, the worker's report is a claim. Each project's tests are its own checks on GitHub.
	workflows, _ := m.git(ctx, m.task.Dir, "ls-tree", "--name-only", m.before, ".github/workflows/")
	if m.hosted == "" || workflows == "" {
		m.at.Cause = heldByRule
		return "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you."
	}
	return ""
}

// reservedFiles says, for each kind of file that merges only with the user, what a card calls the change to one, by its
// git mode or by its name.
var reservedFiles = map[string]string{
	"120000":                          "a link, %s, and links merge only with you.",
	"100755":                          "a program, %s, and programs merge only with you.",
	"160000":                          "a repository inside this one, %s, and those merge only with you.",
	hiddenFile:                        "a hidden file, %s, and hidden files merge only with you.",
	strings.ToLower(commandmentsFile): "your principles, %s, and they change only with you.",
	goalsFile:                         "the goals hq works toward, %s, and they change only with you.",
}

// hiddenFile is the kind of a file whose name, or a folder's above it, starts with a dot.
const hiddenFile = "hidden"

// names is a path's names, in lower case, that the rules on files read. A .gitignore runs nothing, so it is left out.
func names(path string) []string {
	parts := strings.Split(strings.ToLower(path), "/")
	if parts[len(parts)-1] == ".gitignore" {
		return parts[:len(parts)-1]
	}
	return parts
}

// reserved is why the work merges only with the user whatever a judge says. Their word to merge settles a task hq
// proposed and a secret it made, not a link, a program, a hidden file such as a workflow, their principles or goals.
func (m *merge) reserved(ctx context.Context) string {
	// A task hq proposed, in a review of its work or a loop's read of a repository, is the user's only by a tap, so its
	// work is theirs to read too.
	proposed, err := load(m.site.asks, m.task.ID)
	if err == nil && proposed.Kind == proposal && m.at.Accepted == "" && m.at.Merge == "" {
		m.at.Cause = heldByRule
		return "Not merged: hq proposed this task itself, so its work merges only with you."
	}
	// A secret hq made for the task's worker is placed only on the user's word.
	if len(m.task.Secrets) > 0 && m.at.Accepted == "" && m.at.Merge == "" {
		m.at.Cause = heldByRule
		return "Not merged: hq made a secret in your Bitwarden for this work, so it merges only with you: " +
			strings.Join(m.task.Secrets, ", ")
	}
	raw, err := m.git(ctx, m.task.Dir, "diff", "--raw", "--no-renames", "-z", m.head, m.tip)
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	// The folder the store's principles are linked to holds the user's words whatever it is named, so it is found on disk.
	top, err := m.git(ctx, m.task.Dir, "rev-parse", "--show-toplevel")
	shared, lost := os.Stat(m.site.principles)
	err = errors.Join(err, lost)
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: the folder your principles are kept in cannot be found, " +
			"so nothing shows this change leaves them alone: " + err.Error()
	}
	// Each change is two fields: the old and new file modes with the kind of change, then the path as it is on disk.
	changed := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	for at := 0; at < len(changed); at += 2 {
		// A file the worker's resolution of a conflict left alone is as the user accepted it, with only what the
		// repository's branch brought. A link or a program is held for what it is, so it is asked of them again.
		accepted := m.at.Accepted != "" && !slices.Contains(m.touched, changed[min(at+1, len(changed)-1)])
		// Each folder above the file is asked of the disk, which knows two spellings of one folder where a comparison of
		// names does not.
		for dir := filepath.Dir(filepath.Join(top, changed[min(at+1, len(changed)-1)])); ; dir = filepath.Dir(dir) {
			above, err := os.Stat(dir)
			if err == nil && os.SameFile(above, shared) && !accepted || err != nil && !errors.Is(err, os.ErrNotExist) {
				m.at.Cause = heldByRule
				return "Not merged: " + changed[min(at+1, len(changed)-1)] +
					" is in the folder your principles are kept in, and they change only with you."
			}
			// The walk goes to the root: the repository may itself sit inside that folder.
			if dir == filepath.Dir(dir) {
				break
			}
		}
		modes, path := strings.Fields(changed[at]), changed[min(at+1, len(changed)-1)]
		// Mode 100644 is an ordinary file and 000000 none: a link, a program or a nested repository is something else.
		ordinary := at+1 < len(changed) && len(modes) == 5 && (modes[0] == ":100644" || modes[0] == ":000000") &&
			(modes[1] == "100644" || modes[1] == "000000")
		parts := names(path)
		named := slices.IndexFunc(parts, func(part string) bool {
			return strings.HasPrefix(part, ".") || part == strings.ToLower(commandmentsFile) || part == goalsFile
		})
		kind := ""
		switch {
		case !ordinary && len(modes) == 5 && modes[1] != "100644" && modes[1] != "000000":
			kind = modes[1]
		case !ordinary && len(modes) == 5:
			// A file that stops being a link or a program changes one as much as a file that becomes one.
			kind = strings.TrimPrefix(modes[0], ":")
		case !ordinary:
			// A change git shows in no form read here is still no ordinary file.
		case accepted || named < 0:
			continue
		case parts[named] == strings.ToLower(commandmentsFile) || parts[named] == goalsFile:
			kind = parts[named]
		default:
			kind = hiddenFile
		}
		m.at.Cause = heldByRule
		return "Not merged: this work changes " +
			fmt.Sprintf(cmp.Or(reservedFiles[kind], "%s, which is not an ordinary file, and those merge only with you."), path)
	}
	return ""
}

// look draws the repository's pages with its screens script on what would land and on the repository's branch, where
// workers run, and lists the pictures that differ. It returns why the work does not land: the script failed on it.
func (m *merge) look(ctx context.Context) string {
	m.changed, m.drawn, m.at.Artifacts = nil, false, nil
	_, absent := m.git(ctx, m.task.Dir, "cat-file", "-e", m.tip+":"+screensScript)
	// Pictures are read from hq's own disk. Work the user accepted, and their word to merge it, is theirs already.
	if absent != nil || m.task.Machine != "" || m.at.Accepted != "" || m.at.Merge != "" {
		return ""
	}
	folder := filepath.Join(scratch, "screens")
	ran, printed, err := m.draw(ctx, m.tip, filepath.Join(m.tree, folder, "after"))
	switch {
	case ctx.Err() != nil:
		return m.halted(ctx.Err())
	case !ran:
		m.at.Cause, m.own = toolFailed, "hq could not draw the repository's pages: "+err.Error()
		return "Not merged: " + m.own
	case err != nil:
		m.at.Cause, m.back = checksFailed, true
		return "Not merged: " + screensScript + " failed on what would land, so a page does not work on a phone or " +
			"for everyone, or could not be drawn. All it printed is in " + folder + "/after.log in the worker's worktree, " +
			"and it ended:\n" + printed + "\n" + err.Error()
	}
	m.drawn = true
	// A branch without the script, or where it fails, has no pictures, so each part of a page the work draws is new.
	_, absent = m.git(ctx, m.task.Dir, "cat-file", "-e", m.head+":"+screensScript)
	if absent == nil {
		_, _, _ = m.draw(ctx, m.head, filepath.Join(m.tree, folder, "before"))
	}
	before, _ := m.pictures(filepath.Join(folder, "before"))
	after, unfit := m.pictures(filepath.Join(folder, "after"))
	if len(unfit) > 0 {
		m.at.Cause, m.back = checksFailed, true
		return "Not merged: " + screensScript + " drew files the judge cannot be shown: " + strings.Join(unfit, ", ") +
			". Each must be a PNG picture of at most " + strconv.Itoa(pictureBytes>>10) + " KiB and " +
			strconv.Itoa(pictureSide) + " pixels a side."
	}
	names := slices.Sorted(maps.Keys(after))
	for name := range before {
		if _, kept := after[name]; !kept {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if !bytes.Equal(before[name], after[name]) {
			m.changed = append(m.changed, name)
		}
	}
	if len(m.changed) > picturesLimit {
		m.at.Cause = heldByRule
		return "Not merged: the work changes " + strconv.Itoa(len(m.changed)) + " parts of the repository's pages, " +
			"more than the judge is shown at once, so it is yours to look at."
	}
	// A card the work is left to the user on shows each part that changed, before and after.
	for _, name := range m.changed {
		if _, drawn := before[name]; drawn {
			m.at.Artifacts = append(m.at.Artifacts, filepath.Join(folder, "before", name))
		}
		if _, drawn := after[name]; drawn {
			m.at.Artifacts = append(m.at.Artifacts, filepath.Join(folder, "after", name))
		}
	}
	return ""
}

// draw runs the screens script on commit in a clone made for it alone, where workers run, into folder. It returns
// whether the script ran, and the end of what it printed, all of which is kept beside folder.
func (m *merge) draw(ctx context.Context, commit, folder string) (bool, string, error) {
	limited, stop := context.WithTimeout(ctx, checksTimeout)
	defer stop()
	ran, printed := false, ""
	err := m.site.inClone(limited, m.task.Dir, commit, func(clone string) error {
		var err error
		ran = true
		printed, err = m.site.run(
			limited, m.site.pool, "", clone, "", "sh", "-c",
			`rm -rf "$2" && mkdir -p "$2" || exit; "$1" "$2" > "$2.log" 2>&1; ended=$?; tail -c "$3" "$2.log"; exit "$ended"`,
			"sh", filepath.Join(clone, screensScript), folder, strconv.Itoa(outputLimit),
		)
		return err
	})
	return ran, strings.ToValidUTF8(printed, ""), err
}

// pictures reads the PNG pictures in folder, inside the worktree, that the judge can be shown, by name, and names the
// files it cannot show. The work's code drew them, so none is read through a link out of the worktree.
func (m *merge) pictures(folder string) (map[string][]byte, []string) {
	read, unfit := map[string][]byte{}, []string(nil)
	tree, err := os.OpenRoot(m.tree)
	if err != nil {
		return read, nil
	}
	defer func() { _ = tree.Close() }()
	listed, err := tree.Open(folder)
	if err != nil {
		return read, nil
	}
	entries, _ := listed.ReadDir(-1)
	_ = listed.Close()
	for _, found := range entries {
		path := filepath.Join(folder, found.Name())
		info, err := tree.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > pictureBytes {
			unfit = append(unfit, found.Name())
			continue
		}
		data, err := tree.ReadFile(path)
		shape, unread := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || unread != nil || shape.Width > pictureSide || shape.Height > pictureSide {
			unfit = append(unfit, found.Name())
			continue
		}
		read[found.Name()] = data
	}
	slices.Sort(unfit)
	return read, unfit
}

// judge has the judge read the diff that would land, unless it passed that very diff in an earlier pass, and reads its
// verdict: the work may merge, goes back to its worker, or is the user's to weigh.
func (m *merge) judge(ctx context.Context) string {
	// As text and with no outside driver: the judge must be shown the bytes that land, whatever git is set to display.
	// Work the user accepted is judged by its worker's resolution alone. One that changed nothing has nothing to judge.
	diff, err := m.resolved, error(nil)
	if m.at.Accepted == "" {
		diff, err = m.git(ctx, m.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", m.head, m.tip)
	}
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	if m.at.Accepted != "" && diff == "" {
		return ""
	}
	if len(diff) > diffLimit {
		m.at.Cause = heldByRule
		return tooLarge
	}
	// A later pass whose diff is byte for byte the one the judge passed keeps that verdict: a second one could only flip
	// by chance.
	if digest(diff) == m.judged {
		return ""
	}
	// The diff is another agent's text. A marker it cannot guess keeps it from passing for the end of the diff.
	heard, err := m.hear(ctx, diff, rand.Text())
	// Work its judge could not hold to the user's principles and grades is the user's to weigh.
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	var verdict judgement
	spent, err := m.consult(ctx, heard.prompt, judgeSchema, judgeRules, &verdict, heard.flags...)
	m.refused = spent.Refused
	if err != nil {
		m.own = "the judge did not answer: " + err.Error()
		m.at.Cause = toolFailed
		return "Not merged: the judge did not answer: " + err.Error()
	}
	// A verdict with a part missing is no verdict, and the user weighs the work.
	if verdict.Meets == nil || verdict.Exact == nil || verdict.Safe == nil || verdict.Certain == nil {
		m.at.Cause = judgedNo
		return "Not merged. The judge gave no full verdict: " + verdict.Why
	}
	// A change to what a page does is used before it is judged, once for each diff, where the repository draws its pages.
	if verdict.Drive && m.drawn && m.driven != digest(diff) {
		note := m.drive(ctx)
		if note != "" {
			return note
		}
		m.driven = digest(diff)
		return m.judge(ctx)
	}
	return m.sentence(diff, heard, verdict)
}

// judgement is the judge's verdict on a change. Every answer must be true to merge, so a verdict with a part missing
// sends the work to the user.
type judgement struct {
	Meets    *bool  `json:"meets"`
	Exact    *bool  `json:"nothing_extra"`
	Safe     *bool  `json:"low_risk"`
	Certain  *bool  `json:"certain"`
	Why      string `json:"why"`
	Drive    bool   `json:"drive"`
	Criteria []struct {
		Met bool `json:"met"`
	} `json:"criteria"`
}

// hearing is what the judge is shown of a change, the items its verdict marks, and whether the user grades it.
type hearing struct {
	prompt   string
	flags    []string
	criteria []string
	due      bool
}

// hear is what the judge is shown of the diff, fenced by fence: what was asked, the user's principles, and for a
// change that shows, the rules of their design standard, their grades and the pictures.
func (m *merge) hear(ctx context.Context, diff, fence string) (hearing, error) {
	heard := hearing{prompt: m.brief, criteria: m.task.Criteria}
	if m.at.Accepted != "" {
		heard.prompt, heard.criteria = heard.prompt+resolvedAsk, nil
	}
	if len(heard.criteria) > 0 {
		heard.prompt += "\nThe checklist the orchestrator wrote from it, which the worker was given:\n- " +
			strings.Join(heard.criteria, "\n- ") + "\n"
	}
	m.site.mu.Lock()
	document, exchanges, err := m.site.said()
	m.site.mu.Unlock()
	if err != nil {
		return hearing{}, fmt.Errorf(
			"hq could not read your principles, so the judge could not hold the work to them: %w", err,
		)
	}
	if stated := principles(document, exchanges); stated != "" {
		heard.prompt += "\nPrinciples the user has stated:\n" + stated
	}
	// A change that shows is held to each rule of the user's design standard, in their words, and to their grades.
	grades, merged, err := m.site.grading()
	if err != nil {
		return hearing{}, fmt.Errorf("hq could not read your grades of earlier changes: %w", err)
	}
	if rules := designRules(document); len(m.changed) > 0 && len(rules) > 0 {
		heard.prompt += "\nThe rules of the user's design standard, which the checklist goes on with:\n- " +
			strings.Join(rules, "\n- ") + "\n"
		heard.criteria = append(slices.Clone(heard.criteria), rules...)
	}
	// A change that shows goes to the user to grade, with the judge's verdict kept from them, whenever that verdict would
	// act alone: until the judge agrees with their grades, and now and then after.
	if len(m.changed) > 0 {
		heard.prompt += m.taste(grades)
		heard.due = gradesDue(grades, merged) && !m.held
	}
	heard.prompt += m.recall(ctx, diff, fence)
	// The judge reads what was asked and the diff, never the worker's report, so the worker cannot argue its case.
	heard.prompt += "\nThe diff, between two lines that read " + fence + ":\n" + fence + "\n" + diff + "\n" + fence + "\n"
	driven := m.driven == digest(diff)
	if driven {
		heard.prompt += "\nAn agent hq started used the change in a copy of the repository. Its report, between two " +
			"lines that read " + fence + ":\n" + fence + "\n" + m.drove + "\n" + fence + "\n"
	}
	if len(m.changed) > 0 || driven {
		heard.prompt, heard.flags = m.shown(heard.prompt, driven), []string{"--input-format", "stream-json"}
	}
	return heard, nil
}

// sentence is what the judge's full verdict on the diff does with the work: it merges, goes back to its worker, or is
// the user's to weigh or to grade. It returns why the work does not merge.
func (m *merge) sentence(diff string, heard hearing, verdict judgement) string {
	// A judge that cannot tell from the diff gives the worker no reason it could put right, so the user weighs the work.
	if !*verdict.Certain {
		m.at.Cause = judgedNo
		return "Not merged. The judge could not tell from the diff: " + verdict.Why
	}
	// Each item is matched to its verdict by place, and named in hq's own copy of its words. One with no verdict is not
	// met.
	unmet := ""
	for at, item := range heard.criteria {
		if at >= len(verdict.Criteria) || !verdict.Criteria[at].Met {
			unmet += "\n- " + item
		}
	}
	if *verdict.Meets && *verdict.Exact && *verdict.Safe && unmet == "" {
		if heard.due {
			return m.grade(wouldMerge + verdict.Why)
		}
		m.reason, m.judged = "The judge: "+verdict.Why, digest(diff)
		return ""
	}
	// Work that is wrong, does more than was asked or misses an item goes back to its worker, risky or not. Only right
	// work that is risky is the user's to weigh.
	m.back = !*verdict.Meets || !*verdict.Exact || unmet != ""
	m.at.Cause = judgedNo
	found := verdict.Why
	if unmet != "" {
		found += "\nNot met:" + unmet
	}
	if !m.back {
		return "Not merged. The judge: " + found
	}
	// A second turn-down of the same diff, or for the same reason, is one the worker has not put right, so the user
	// weighs it.
	rejected, reason := digest(diff), cmp.Or(unmet, flat(verdict.Why))
	if rejected == m.at.Rejected || reason != "" && reason == m.at.Reason {
		m.back = false
		return "Not merged. The judge: " + found + "\n\nThe judge turned this work down before, with the same diff or " +
			"for the same reason, so hq has not sent it back again."
	}
	if heard.due {
		return m.grade(wouldSendBack + found)
	}
	m.at.Rejected, m.at.Reason, m.at.Since = rejected, reason, m.before
	return "Not merged. The judge: " + found
}

// grade puts a change that shows to the user, who grades it from its pictures, and keeps what the judge would have
// done until they answer.
func (m *merge) grade(verdict string) string {
	m.back, m.at.Cause, m.at.Verdict = false, graded, verdict
	return gradeNote
}

// gradesDue reports whether the user grades the next change that shows: until enough of their last grades agree with
// the judge, and once it has merged enough alone since their last.
func gradesDue(grades []entry, merged int) bool {
	agreed := 0
	for _, done := range grades[max(0, len(grades)-gradesNeeded):] {
		if strings.HasPrefix(done.Verdict, wouldMerge) == approved(done.Answer) {
			agreed++
		}
	}
	return len(grades) < gradesNeeded || agreed < agreesNeeded || merged >= spotChecked
}

// grading lists the user's grades of changes that showed on a repository's pages, oldest first, with how many changes
// the judge has merged alone since the last of them. A Retry or a close is no grade.
func (s *server) grading() ([]entry, int, error) {
	s.mu.Lock()
	logged, err := answered(s.asks)
	s.mu.Unlock()
	if err != nil {
		return nil, 0, err
	}
	slices.SortFunc(logged, func(a, b entry) int { return a.Answered.Compare(b.Answered) })
	var grades []entry
	merged := 0
	for _, done := range logged {
		does, _, _ := asks(done.Answer)
		switch {
		case done.Kind != review:
		case done.Cause == graded && done.By == device && done.Answer != retry && does != closeTask:
			grades, merged = append(grades, done), 0
		case done.By == orchestrator && done.Answer == accept:
			merged++
		}
	}
	return grades, merged, nil
}

// approved reports an answer that merges the work as it stands.
func approved(answer string) bool {
	does, _, change := asks(answer)
	return does == accept && change == ""
}

// taste is what the judge is shown of the user's last grades: each task in its words, and what the user did with it.
func (m *merge) taste(grades []entry) string {
	if len(grades) == 0 {
		return ""
	}
	shown := "\nThe user's own grades of earlier changes that showed on the pages, newest first:\n"
	for _, done := range slices.Backward(grades[max(0, len(grades)-gradesNeeded):]) {
		m.site.mu.Lock()
		task, _ := load(m.site.tasks, done.Session)
		m.site.mu.Unlock()
		answer := "They sent it back: " + flat(done.Answer)
		if approved(done.Answer) {
			answer = "They merged it."
		}
		// A grade outlives its task, which may have been removed.
		if task.Subject != "" {
			answer = "Task: " + flat(task.Subject) + " " + answer
		}
		shown += "- " + answer + "\n"
	}
	return shown
}

// designRules are the rules of the user's design standard, the bold words of each numbered item under their
// document's heading designHeading, in their words.
func designRules(document string) []string {
	var rules []string
	within := false
	for line := range strings.Lines(document) {
		if heading, found := strings.CutPrefix(line, "#"); found {
			within = strings.EqualFold(strings.TrimSpace(strings.TrimLeft(heading, "#")), designHeading)
			continue
		}
		if rule := designRule.FindStringSubmatch(line); within && rule != nil {
			rules = append(rules, rule[1])
		}
	}
	return rules
}

// designHeading heads the design standard in the user's document of principles.
const designHeading = "Human-friendly design"

// designRule matches a numbered item of the user's document and takes its bold words.
var designRule = regexp.MustCompile(`^\d+\.\s+\*\*(.+?)\*\*`)

// shown is the judge's prompt as a message of Claude Code's stream-json input, followed by each picture of a part of a
// page that changed, before and after, and by each picture a test drive of the change kept.
func (m *merge) shown(prompt string, driven bool) string {
	type source struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	}
	type part struct {
		Type   string  `json:"type"`
		Text   string  `json:"text,omitempty"`
		Source *source `json:"source,omitempty"`
	}
	// The kind of a part that holds words.
	const text = "text"
	var parts []part
	add := func(words string, picture []byte) {
		parts = append(parts, part{Type: text, Text: words})
		if picture != nil {
			parts = append(parts,
				part{Type: "image", Source: &source{"base64", "image/png", base64.StdEncoding.EncodeToString(picture)}})
		}
	}
	add(prompt+"\nEach picture follows a line that names it.\n", nil)
	folder := filepath.Join(scratch, "screens")
	before, _ := m.pictures(filepath.Join(folder, "before"))
	after, _ := m.pictures(filepath.Join(folder, "after"))
	for _, name := range m.changed {
		if picture, drawn := before[name]; drawn {
			add("Before: "+name, picture)
		}
		if picture, drawn := after[name]; drawn {
			add("After: "+name, picture)
		}
	}
	if driven {
		kept, _ := m.pictures(filepath.Join(scratch, "drive"))
		names := slices.Sorted(maps.Keys(kept))
		for _, name := range names[:min(len(names), picturesLimit)] {
			add("From the test drive: "+name, kept[name])
		}
	}
	type content struct {
		Role    string `json:"role"`
		Content []part `json:"content"`
	}
	line, _ := json.Marshal(struct {
		Type    string  `json:"type"`
		Message content `json:"message"`
	}{"user", content{"user", parts}})
	return string(line) + "\n"
}

// drive has an agent use the change in a clone of what would land, as the user would, within the task's budget, and
// keeps its report and its pictures for the judge. It approves nothing. It returns why the work does not land.
func (m *merge) drive(ctx context.Context) string {
	m.site.mu.Lock()
	allowed, unknown := m.site.budget(m.task.Dir)
	stored, unread := load(m.site.tasks, m.task.ID)
	m.site.mu.Unlock()
	limit := driveDollars
	if left, _ := remaining(allowed, stored); left > 0 && allowed.Rate > 0 {
		limit = min(limit, max(left*allowed.Rate, 0.01))
	}
	used := stored.Budget > 0 && stored.Total >= stored.Budget || allowed.Share > 0 && allowed.Used >= allowed.Share
	if errors.Join(unknown, unread) == nil && used {
		m.at.Cause = heldByRule
		return "Not merged: the judge asked to use the change before it decides, and the task or its repository has " +
			"used its budget, so the change is yours to look at."
	}
	var drove struct {
		Report string `json:"report"`
	}
	limited, stop := context.WithTimeout(ctx, driveTimeout)
	defer stop()
	folder := filepath.Join(m.tree, scratch, "drive")
	err := m.site.inClone(limited, m.task.Dir, m.tip, func(clone string) error {
		temporary, _ := json.Marshal(filepath.Join(clone, scratch))
		_, made := m.site.run(limited, m.site.pool, "", clone, "", "mkdir", "-p", filepath.Join(scratch, "drive"))
		spent, err := m.site.claude(
			limited, m.site.pool, "", clone, m.brief+"\nThe files the change touches:\n"+m.at.Shown+"\n\n"+driveAsk,
			driveSchema, &drove, modelFlag, cmp.Or(m.task.Model, workerModel), "--restricted",
			toolsFlag, "Read,Edit,Write,Glob,Grep,Bash", "--permission-mode", "auto", "--no-session-persistence",
			"--max-budget-usd", strconv.FormatFloat(limit, 'f', 2, 64),
			"--settings", `{"env":{"TMPDIR":`+string(temporary)+`}}`, "--append-system-prompt", driveRules,
		)
		m.charge(spent.Dollars)
		m.refused = spent.Refused
		// The drive's pictures go to the worktree, which outlives the clone.
		_, copied := m.site.run(
			context.WithoutCancel(limited), m.site.pool, "", "", "", "sh", "-c",
			`rm -rf "$2" && mkdir -p "$2" && cp -R "$1/." "$2"`, "sh", filepath.Join(clone, scratch, "drive"), folder,
		)
		return errors.Join(made, err, copied)
	})
	if ctx.Err() != nil {
		return m.halted(ctx.Err())
	}
	// A drive stopped at its budget still reports what it saw.
	if err != nil && strings.TrimSpace(drove.Report) == "" {
		m.at.Cause, m.own = toolFailed, "the test drive of the change did not run: "+err.Error()
		return "Not merged: " + m.own
	}
	m.drove = strings.TrimSpace(drove.Report)
	kept, _ := m.pictures(filepath.Join(scratch, "drive"))
	names := slices.Sorted(maps.Keys(kept))
	for _, name := range names[:min(len(names), picturesLimit)] {
		m.at.Artifacts = append(m.at.Artifacts, filepath.Join(scratch, "drive", name))
	}
	return ""
}

// recall is what the judge is shown of the last time it turned this work down: its reason then, and what the worker
// changed since. It is nothing when there was none, or when that change cannot be read, is empty or does not fit.
func (m *merge) recall(ctx context.Context, diff, fence string) string {
	if m.at.Reason == "" || m.at.Since == "" {
		return ""
	}
	since, err := m.git(ctx, m.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", m.at.Since, m.before)
	if err != nil || since == "" || len(diff)+len(since) > diffLimit {
		return ""
	}
	// Its own earlier reason is model text shaped by a diff, so it is fenced like the diff. The whole diff still follows.
	return "\nYou turned this work down before. Your reason then, between two lines that read " + fence + ":\n" +
		fence + "\n" + m.at.Reason + "\n" + fence + "\n" +
		"\nWhat the worker changed since, between two lines that read " + fence + ":\n" + fence + "\n" + since + "\n" +
		fence + "\n"
}

// script runs the repository's CI script on the worker's commit, in the worker's clone and on its machine, where the
// worker's own code runs already. It returns why the work does not pass. A commit without the script has none to run.
func (m *merge) script(ctx context.Context) string {
	m.ran = ""
	_, absent := m.git(ctx, m.task.Dir, "cat-file", "-e", m.before+":"+ciScript)
	if absent != nil {
		return ""
	}
	// All it prints is kept in the worker's scratch directory, where the worker can search it. Only its end comes back.
	printed, err := m.limited(
		ctx, checksTimeout, cmp.Or(m.task.Machine, m.site.pool), m.tree, "", "sh", "-c",
		`mkdir -p "$2" || exit; "$1" > "$2/ci.log" 2>&1; ended=$?; tail -c "$3" "$2/ci.log"; exit "$ended"`,
		"sh", filepath.Join(m.tree, ciScript), filepath.Join(m.tree, scratch), strconv.Itoa(outputLimit),
	)
	switch {
	case err == nil:
		m.ran = "hq ran the repository's CI script on the worker's commit, and it passed."
		m.at.Checks = m.ran
		return ""
	case ctx.Err() != nil:
		return m.halted(ctx.Err())
	}
	m.ran = "hq ran the repository's CI script on the worker's commit, and it failed."
	m.at.Checks = m.ran
	note := "Not merged: " + ciScript + " failed on the worker's commit, as it would in CI. All it printed is in " +
		scratch + "/ci.log in the worker's worktree, and it ended:\n" + strings.ToValidUTF8(printed, "") + "\n" + err.Error()
	// A script that fails on the repository's branch too is no fault of the work's, and waits on a task to fix it. It
	// runs there in a clone, where workers run. One that could not run there says nothing either way.
	failing := false
	_, absent = m.git(ctx, m.task.Dir, "cat-file", "-e", m.head+":"+ciScript)
	if absent == nil && m.task.Machine == "" {
		_ = m.site.inClone(ctx, m.task.Dir, m.head, func(clone string) error {
			_, err := m.limited(
				ctx, checksTimeout, m.site.pool, clone, "", "sh", "-c", `"$1" > /dev/null 2>&1`, "sh",
				filepath.Join(clone, ciScript),
			)
			failing = err != nil && ctx.Err() == nil && !offline(err)
			return nil
		})
	}
	if failing {
		m.at.Cause = stalled
		return note + "\nIt fails on the repository's branch too, at " + m.head + "."
	}
	// What lands is the work with the branch merged in, as GitHub's checks read it, and the branch may have been fixed
	// since the worker began. That merge passing is the work passing.
	if m.tip != m.before && m.task.Machine == "" &&
		m.site.passes(ctx, m.task.Dir, m.tip, "", ciScript+" > /dev/null 2>&1") {
		m.ran = "hq ran the repository's CI script on the worker's commit merged with the repository's branch, " +
			"and it passed."
		m.at.Checks = m.ran
		return ""
	}
	if ctx.Err() != nil {
		return m.halted(ctx.Err())
	}
	m.at.Cause, m.back, m.red = checksFailed, true, true
	return note
}

// checks pushes the commit to the pull request, waits for the checks on GitHub that count and lists them for the card.
// It returns why the work does not merge: a push or check that failed, checks that could not run, or a moved branch.
func (m *merge) checks(ctx context.Context, pushed string) string {
	var err error
	_, m.link, err = m.publish(ctx, pushed, m.accepted)
	if err != nil {
		m.at.Cause = pushFailed
		m.at.Checks = m.ran
		return "Not merged: " + err.Error()
	}
	// The work is on origin now, whatever kept it off before.
	m.at.Unpushed = ""
	required, err := m.required(ctx)
	if err != nil {
		return m.halted(err)
	}
	// ended is how each check that ran ended, by its name.
	ended := map[string]string{}
	runs, note := m.started(ctx, pushed, required)
	// Checks that could not run are run again, rechecks times, before hq gives up on them.
	// Checks GitHub refused to start are no fault of the work's or of CI's: they are run again until GitHub starts them.
	refusals := 0
	for again, wait := 0, startPoll; note == ""; {
		clear(ended)
		m.idle, m.down = nil, ""
		var pending []string
		for _, run := range strings.Fields(runs) {
			still := false
			if note == "" {
				note, still = m.watched(ctx, run, required, ended)
			}
			if still {
				pending = append(pending, run)
			}
		}
		if note == "" && len(m.idle) > 0 {
			refusals++
			note = m.unstarted(ctx, wait)
			wait = min(2*wait, checksTimeout)
			continue
		}
		missing := slices.DeleteFunc(slices.Clone(required), func(name string) bool { return ended[name] != "" })
		if note != "" || len(pending) == 0 && len(missing) == 0 {
			break
		}
		// GitHub can list a run of the commit after its others. One listed since is watched before any is run again.
		listed, failed := m.started(ctx, pushed, required)
		if failed != "" || len(strings.Fields(listed)) > len(strings.Fields(runs)) {
			runs, note = listed, failed
			continue
		}
		times := " each of the " + strconv.Itoa(rechecks+1) + " times hq ran them."
		what := "the checks on the pull request were still going after " + elapsed(checksTimeout) + "," + times
		if len(pending) == 0 {
			what = "the repository's branch requires " + strings.Join(missing, ", ") +
				", and no check by that name ran on the pull request," + times + " hq reads only the checks of GitHub Actions."
		}
		if again == rechecks {
			note = m.stalled(ctx, what)
			break
		}
		note = m.rerun(ctx, runs, pending)
		again++
	}
	// Once GitHub starts the checks, the task no longer says it would not.
	if refusals > 0 || m.task.Down != "" {
		m.site.amend(m.task.ID, func(stored *entry) { stored.Down = "" })
	}
	m.list(required, ended)
	switch {
	case note != "":
		return note
	// A run that was skipped or neutral tested nothing, and nothing merges untested without the user.
	case m.at.By == orchestrator && !slices.Contains(slices.Collect(maps.Values(ended)), "success"):
		m.at.Cause = heldByRule
		return "Not merged: no check on the pull request passed, and nothing merges untested without you."
	}
	return m.mergeable(ctx)
}

// rerun runs the checks again: the runs still going, each cancelled first since GitHub runs again only a run that has
// ended, or else every run. It returns why the checks could not be run again.
func (m *merge) rerun(ctx context.Context, runs string, pending []string) string {
	again := pending
	if len(pending) == 0 {
		again = strings.Fields(runs)
	}
	for _, run := range again {
		var err error
		if len(pending) > 0 {
			_, err = m.gh(ctx, gitTimeout, "", "run", "cancel", run)
			if err == nil {
				_, err = m.reach(ctx, checksTimeout, "run", "watch", run)
			}
		}
		if err == nil {
			_, err = m.gh(ctx, gitTimeout, "", "run", "rerun", run)
		}
		switch {
		case ctx.Err() != nil:
			return m.halted(ctx.Err())
		case err != nil:
			return m.stalled(ctx, "hq could not start the checks' run "+run+" on the pull request again: "+err.Error())
		}
	}
	return ""
}

// unstarted says on the task that GitHub did not start its checks, tells the user once for every task GitHub's words
// hold back, waits, and has GitHub run them again. It returns why it could not.
func (m *merge) unstarted(ctx context.Context, wait time.Duration) string {
	down := "GitHub did not start the checks of this work, so it cannot merge. hq runs them again until GitHub starts " +
		"them. " + wentWrong + m.down
	m.site.mu.Lock()
	tasks, err := answered(m.site.tasks)
	told := err != nil || slices.ContainsFunc(tasks, func(task entry) bool {
		return task.Answered.IsZero() && task.Down == down
	})
	stored, err := load(m.site.tasks, m.task.ID)
	if err == nil && stored.Down != down {
		stored.Down = down
		err = write(m.site.tasks, stored)
		m.site.touch()
	}
	m.site.mu.Unlock()
	if !told && err == nil {
		m.site.push(ctx, entry{ID: m.task.ID, Dir: m.task.Dir, Repo: m.task.Repo, Machine: m.task.Machine},
			"GitHub is not starting this repository's checks. Can you fix what it says on the Queue?")
	}
	select {
	case <-ctx.Done():
		return m.halted(ctx.Err())
	case <-time.After(wait):
	}
	for _, run := range m.idle {
		_, err = m.reach(ctx, gitTimeout, "run", "rerun", run)
		if err != nil {
			return m.halted(err)
		}
	}
	return ""
}

// required is the names of the checks the repository's branch requires on GitHub, by its protection and its rulesets.
func (m *merge) required(ctx context.Context) ([]string, error) {
	branch := strings.TrimPrefix(m.branch, "refs/heads/")
	protected, err := m.reach(
		ctx, gitTimeout, "api", "repos/"+m.hosted+"/branches/"+branch,
		"--jq", ".protection.required_status_checks.contexts[]?",
	)
	if err != nil {
		return nil, err
	}
	ruled, err := m.reach(
		ctx, gitTimeout, "api", "repos/"+m.hosted+"/rules/branches/"+branch,
		"--jq", `.[] | select(.type == "required_status_checks") | .parameters.required_status_checks[].context`,
	)
	names := slices.DeleteFunc(strings.Split(protected+"\n"+ruled, "\n"), func(name string) bool { return name == "" })
	slices.Sort(names)
	return slices.Compact(names), err
}

// started is the Actions runs on the pushed commit, once GitHub has started them, with none for a repository without
// workflows or required checks. When none start, hq closes and reopens the pull request, up to rechecks times.
func (m *merge) started(ctx context.Context, pushed string, required []string) (string, string) {
	list := []string{"run", "list", "--commit", pushed, "--json", "databaseId", "--jq", ".[].databaseId"}
	runs, err := m.reach(ctx, gitTimeout, list...)
	workflows, unread := m.git(ctx, m.task.Dir, "ls-tree", "--name-only", pushed, ".github/workflows/")
	if err == nil && workflows == "" && unread == nil && len(required) == 0 {
		return runs, ""
	}
	for since, reopened := time.Now(), 0; err == nil && runs == ""; {
		if time.Since(since) > startWait*time.Duration(reopened+1) {
			// GitHub starts no workflow for a pull request that conflicts with its branch, which is the worker's to resolve.
			found := m.mergeable(ctx)
			if found != "" {
				return "", found
			}
			if reopened == rechecks {
				return "", m.stalled(ctx, "no check started on the pull request, even after hq closed and reopened it "+
					strconv.Itoa(rechecks)+" times to start them.")
			}
			// GitHub runs a pull request's workflows again when it is reopened.
			_, err = m.reach(ctx, gitTimeout, "pr", "close", m.label)
			if err == nil {
				_, err = m.reach(ctx, gitTimeout, "pr", "reopen", m.label)
			}
			reopened++
		}
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(startPoll):
		}
		if err == nil {
			runs, err = m.reach(ctx, gitTimeout, list...)
		}
	}
	if err != nil {
		return "", m.halted(err)
	}
	return runs, ""
}

// watched waits for one run to end, and notes how each of its jobs ended. It returns why the work may not merge on it,
// a check that counts failed, and whether the run is still going after checksTimeout.
func (m *merge) watched(ctx context.Context, run string, required []string, ended map[string]string) (string, bool) {
	// A watch that runs out its limit leaves the run going, which its status then says.
	_, _ = m.reach(ctx, checksTimeout, "run", "watch", run)
	viewed := ""
	if ctx.Err() == nil {
		viewed, _ = m.reach(
			ctx, gitTimeout, "run", "view", run, "--json", "status,conclusion,jobs",
			"--jq", `.status, .conclusion, (.jobs[] | .name + "\t" + .conclusion + "\t" + (.steps | length | tostring) + `+
				`"\t" + (.databaseId | tostring))`,
		)
	}
	if ctx.Err() != nil {
		return m.halted(ctx.Err()), false
	}
	status, viewed, _ := strings.Cut(viewed, "\n")
	conclusion, jobs, _ := strings.Cut(viewed, "\n")
	// Skipped and neutral are no failure, as GitHub reads them for a required check.
	passing := []string{"success", "skipped", "neutral"}
	failed := len(required) == 0 && !slices.Contains(passing, conclusion)
	// A job that counts and failed with no step run is one GitHub may not have started. Any other failure ran.
	var unstarted []string
	ran := false
	for line := range strings.Lines(jobs) {
		name, rest, _ := strings.Cut(strings.TrimSpace(line), "\t")
		state, rest, _ := strings.Cut(rest, "\t")
		steps, job, _ := strings.Cut(rest, "\t")
		ended[name] = cmp.Or(state, "pending")
		failed = failed || slices.Contains(required, name) && !slices.Contains(passing, state)
		switch {
		case len(required) > 0 && !slices.Contains(required, name) || slices.Contains(passing, state):
		case state == gitHubFailed && steps == "0" && job != "":
			unstarted = append(unstarted, job)
		default:
			ran = true
		}
	}
	if status != "completed" {
		return "", true
	}
	if failed && !ran && len(unstarted) > 0 {
		m.down = m.refusal(ctx, unstarted[0])
		if m.down != "" {
			m.idle = append(m.idle, run)
			return "", false
		}
	}
	// A run that failed is the worker's to put right, with the log of the steps that failed.
	if failed {
		return m.blame(ctx, run, conclusion), false
	}
	return "", false
}

// refusal is GitHub's words for why it did not start a job, or none when the work may have stopped it: a job that names
// a workflow file, or work whose own change touched .github.
func (m *merge) refusal(ctx context.Context, job string) string {
	said, err := m.reach(
		ctx, gitTimeout, "api", "repos/"+m.hosted+"/check-runs/"+job+"/annotations", "--jq", `.[] | .path + "\t" + .message`,
	)
	if err != nil || strings.Contains(said, ".github/") || m.ownWorkflows(ctx) {
		return ""
	}
	var words []string
	for line := range strings.Lines(said) {
		_, message, _ := strings.Cut(strings.TrimSpace(line), "\t")
		words = append(words, message)
	}
	return strings.TrimSpace(strings.Join(words, " "))
}

// gitHubFailed is how GitHub says a job or a run failed.
const gitHubFailed = "failure"

// concluded is how a job on GitHub ended, in the card's words, by the word GitHub gives, or hq's while it runs. Words
// such as skipped and cancelled read as GitHub gives them.
var concluded = map[string]string{
	"success": "passed", gitHubFailed: "failed", "neutral": "ended neutral", "timed_out": "timed out",
	"pending": "still running",
}

// list is what the card says of the checks: hq's run of the CI script, then each check on GitHub that counts and how it
// ended. One hq has no end for, as when another failed first, has no result.
func (m *merge) list(required []string, ended map[string]string) {
	names := required
	if len(required) == 0 {
		names = slices.Sorted(maps.Keys(ended))
	}
	lines := make([]string, 0, len(names)+2)
	lines = append(lines, m.ran, "Checks on GitHub that the repository's branch requires:")
	if len(required) == 0 {
		lines[1] = "Checks on GitHub. The repository's branch requires none, so each that ran counts:"
	}
	for _, name := range names {
		lines = append(lines, "- "+name+": "+cmp.Or(concluded[ended[name]], ended[name], "no result"))
	}
	if len(names) == 0 {
		lines[1] = "The pull request has no checks on GitHub."
	}
	m.at.Checks = strings.TrimSpace(strings.Join(lines, "\n"))
}

// mergeable is why the pull request would not merge into its branch: the branch moved since the work was merged with
// it, or GitHub finds a conflict or a branch out of date, for which the branch is merged into the worker's worktree.
func (m *merge) mergeable(ctx context.Context) string {
	// The merge lands on origin's branch as it is then. One that moved since the work was merged with it has not been
	// checked with the work, and is merged again with the branch as it is now.
	listed, err := m.git(ctx, m.task.Dir, "ls-remote", origin, m.branch)
	if err == nil && !strings.HasPrefix(listed, m.head+"\t") {
		return m.overtaken()
	}
	// GitHub works out whether a pull request merges a moment after a push, and says UNKNOWN until then.
	state := "UNKNOWN"
	for asked := 0; strings.HasPrefix(state, "UNKNOWN") && asked < unknownLimit; asked++ {
		if asked > 0 {
			select {
			case <-ctx.Done():
				return m.halted(ctx.Err())
			case <-time.After(startPoll):
			}
		}
		var err error
		state, err = m.reach(
			ctx, gitTimeout, "pr", "view", m.label, "--json", "mergeable,mergeStateStatus",
			"--jq", `.mergeable + " " + .mergeStateStatus`,
		)
		if err != nil {
			return m.halted(err)
		}
	}
	found := ""
	switch {
	case strings.HasPrefix(state, "CONFLICTING") || strings.HasSuffix(state, " DIRTY"):
		found = "Not merged: GitHub says the pull request conflicts with the repository's branch."
	case strings.HasSuffix(state, " BEHIND"):
		found = "Not merged: GitHub says the pull request is out of date with the repository's branch."
	default:
		return ""
	}
	m.at.Cause = conflicted
	err = m.replay(ctx, m.head)
	if err != nil {
		m.at.Cause = toolFailed
		return found + " hq could not merge that branch into the worktree: " + err.Error()
	}
	m.back, m.red = true, true
	return found + " hq has merged that branch into the worker's worktree. " +
		"The worker resolves each conflict and commits the merge."
}

// stalled is why checks that hq ran again still could not run. It is never the user's to hear of: work whose own
// change touched .github goes back to its worker, and other work waits on a task to fix CI or hq.
func (m *merge) stalled(ctx context.Context, what string) string {
	m.at.Cause = stalled
	m.back = m.ownWorkflows(ctx)
	m.red = m.back
	return "Not merged: " + what + " See the pull request at " + m.link + "."
}

// ownWorkflows says whether the work's own change touched .github, where the checks it runs are set up.
func (m *merge) ownWorkflows(ctx context.Context) bool {
	touched, err := m.git(ctx, m.task.Dir, "diff", "--name-only", m.head+"..."+m.before, "--", ".github/")
	return err == nil && touched != ""
}

// halted is what the card says when hq stopped waiting for the checks, which happens as hq stops or the task ends.
func (m *merge) halted(err error) string {
	m.at.Cause = toolFailed
	return "Not merged: hq stopped waiting for the checks on the pull request: " + err.Error()
}

// reach runs gh until GitHub answers, or ctx ends. What hq cannot read is shown on the task and asked for again, never
// put on a card. A watch that runs out its limit, checksTimeout, is a run still pending, and is returned.
func (m *merge) reach(ctx context.Context, limit time.Duration, args ...string) (string, error) {
	for wait, failed := startPoll, false; ; wait = min(2*wait, outage) {
		printed, err := m.gh(ctx, limit, "", args...)
		pending := limit == checksTimeout && errors.Is(err, context.DeadlineExceeded)
		if err == nil || ctx.Err() != nil || pending {
			if failed {
				m.site.amend(m.task.ID, func(stored *entry) { stored.Unread = "" })
			}
			return printed, err
		}
		failed = true
		m.site.amend(m.task.ID, func(stored *entry) {
			stored.Unread = "hq cannot read the checks on GitHub, and keeps trying. If this lasts, check that hq's " +
				"GitHub login can read this repository. " + wentWrong + err.Error()
		})
		select {
		case <-ctx.Done():
			return printed, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// blame says whose a failed run is. It is the worker's to put right, with the end of the log of the steps that failed,
// unless the same workflow fails on the repository's branch too, where the work waits on a task to fix it.
func (m *merge) blame(ctx context.Context, run, conclusion string) string {
	failed, lost := m.gh(ctx, gitTimeout, "", "run", "view", run, "--log-failed")
	// A line is job, step and time, then the text. Past the first error come only cleanup steps, which would fill the
	// limit. The job and step of the last line read are the check that failed.
	var log strings.Builder
	where := ""
	for line := range strings.Lines(failed) {
		columns := strings.SplitN(line, "\t", 3)
		_, text, _ := strings.Cut(columns[len(columns)-1], " ")
		log.WriteString(text)
		if len(columns) == 3 {
			where = ", in job " + strconv.Quote(columns[0]) + ", step " + strconv.Quote(columns[1])
		}
		if strings.HasPrefix(text, "##[error]") {
			break
		}
	}
	// Without its log, the worker is still told that hq could not read it, and why.
	if lost != nil {
		log.WriteString("hq could not read the failed steps' log: " + lost.Error() + "\n")
	}
	m.at.Cause = checksFailed
	found := "Not merged: the checks on the pull request did not pass: run " + run + " ended " + conclusion + where + ".\n"
	tail := strings.ToValidUTF8(log.String()[max(0, log.Len()-outputLimit):], "")
	// The same workflow failing on the commit of the repository's branch that went into the work is no fault of the
	// worker's. A run there that was cancelled or waits on someone says nothing either way.
	workflow, unread := m.gh(
		ctx, gitTimeout, "", "run", "view", run, "--json", "workflowDatabaseId", "--jq", ".workflowDatabaseId",
	)
	if unread == nil && workflow != "" {
		base, err := m.gh(
			ctx, gitTimeout, "", "run", "list", "--commit", m.head, "--workflow", workflow, "--limit", "1",
			"--json", "conclusion", "--jq", ".[].conclusion",
		)
		if err == nil && slices.Contains([]string{gitHubFailed, "timed_out", "startup_failure"}, base) {
			m.at.Cause = stalled
			return found + "The same check fails on the repository's branch too, at " + m.head + ".\n" + tail
		}
	}
	m.back, m.red = true, true
	return found + tail
}

// forward lands the checked commit off GitHub. Origin takes it, and only as a step on from the one the checks were made
// against; then the checkout is fast-forwarded to it. A refusal where the branch moved makes for another pass.
func (m *merge) forward(ctx context.Context) string {
	// This is the user's own checkout: only a fast-forward, never cut off by a cancel, and no file of theirs replaced.
	const pushRefused = "the remote repository refused the push"
	refused, printed, err := pushRefused, "", error(nil)
	if m.pushing {
		_, err = m.git(context.WithoutCancel(ctx), m.task.Dir, "push", "--no-follow-tags", m.target, m.tip+":"+m.branch)
	}
	if err == nil {
		refused = "your copy of " + m.task.Where() + " did not take the work"
		printed, err = m.git(context.WithoutCancel(ctx), m.task.Dir, "merge", "--ff-only", "--no-overwrite-ignore", m.tip)
	}
	if err == nil {
		return ""
	}
	// A refused push or fast-forward runs again once its branch moved; after the push went through, a second pass would
	// land the work twice. A branch that cannot be read is no sign that it moved, so the refusal stands.
	now, unread := m.git(ctx, m.task.Dir, "rev-parse", "HEAD")
	if m.pushing {
		var listed string
		listed, unread = m.git(ctx, m.task.Dir, "ls-remote", m.target, m.branch)
		now, _, _ = strings.Cut(listed, "\t")
	}
	if unread == nil && now != m.head && (!m.pushing || refused == pushRefused) {
		return m.overtaken()
	}
	m.at.Cause = mergeRefused
	return "Not merged: " + refused + ".\n" + err.Error() + "\n" + printed
}

// overtaken marks the pass as one the repository's branch moved under, to be made again, and returns what the card
// says once that has happened on every pass.
func (m *merge) overtaken() string {
	m.moved, m.at.Cause = true, movedOn
	return "Not merged: the repository's branch moved each of the " + strconv.Itoa(unattended) +
		" times hq checked this work, as other work merged there."
}

// clashed tells a worker which files a merge left open in its worktree, and how it ends that merge.
func clashed(files string) string {
	return "hq has left the merge open in the worktree, with conflicts in:\n" + files +
		"\nThe worker resolves each one so that both changes hold, then adds the files and commits, which ends the merge."
}
