package hq

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"uuid"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
)

const (
	// overBudget is how Claude Code names a run it stopped at --max-budget-usd.
	overBudget = "error_max_budget_usd"
	// overTurns is how Claude Code names a run it stopped at --max-turns.
	overTurns = "error_max_turns"
)

// unreachable is what git and gh print when the network could not reach the host, as opposed to a host that answered
// no.
var unreachable = []string{
	"Could not resolve host", "Temporary failure in name resolution", "no such host", "Connection timed out",
	"Connection reset", "Connection refused", "Network is unreachable", "Failed to connect", "error connecting to",
	"i/o timeout", "TLS handshake timeout",
}

// offline reports whether err is the network failing to reach a host, rather than a host that answered.
func offline(err error) bool {
	return slices.ContainsFunc(unreachable, func(sign string) bool { return strings.Contains(err.Error(), sign) })
}

// errNoRunner is the start of the error for a command that no runner took while its caller waited.
var errNoRunner = errors.New("no runner")

// limited runs one command on machine that must end within limit once a runner takes it, and waits for one that is off.
// One cut off from origin or GitHub runs again a few times: a push names its branch, a pull request is looked up first.
func (j *job) limited(
	ctx context.Context, limit time.Duration, machine, dir, input, name string, args ...string,
) (string, error) {
	for wait := reconnect; ; {
		bounded, stop := context.WithTimeout(ctx, limit)
		printed, err := j.site.run(bounded, machine, "", dir, input, name, args...)
		if err != nil && bounded.Err() != nil {
			err = errors.Join(err, bounded.Err())
		}
		stop()
		switch {
		case err == nil || ctx.Err() != nil:
			return strings.TrimSpace(printed), err
		case errors.Is(err, errNoRunner):
		// Git moves a ref only from the value it read, which another git in the repository may have moved meanwhile, as
		// fetches that overlap do. A second try reads it anew.
		case wait <= outage && (offline(err) || strings.Contains(err.Error(), "cannot lock ref")):
			if !rest(ctx, wait) {
				return strings.TrimSpace(printed), err
			}
			wait *= 2
		default:
			return strings.TrimSpace(printed), err
		}
	}
}

// githubTools are the programs hq gives a GitHub token: its own git and gh, which push, check and merge.
var githubTools = []string{"git", "gh"}

// given names each variable that holds one of hq's secrets or settings, and the only programs hq starts with it. No
// program is given Temporal's: only hq itself talks to Temporal, and a cert without its key stops any that would.
var given = map[string][]string{
	"GH_TOKEN": githubTools, "GITHUB_TOKEN": githubTools, "GH_ENTERPRISE_TOKEN": githubTools,
	"GITHUB_ENTERPRISE_TOKEN": githubTools, "BWS_ACCESS_TOKEN": {"bws"}, "TEMPORAL_TLS_CLIENT_KEY_DATA": nil,
	"TEMPORAL_TLS_CLIENT_CERT_DATA": nil, "TEMPORAL_TLS_SERVER_CA_CERT_DATA": nil, "TEMPORAL_TLS_SERVER_NAME": nil,
}

// run runs one command in dir to its end, with input on stdin, and returns what it printed.
// A machine other than hq's own is reached through its runner. A command with an id runs there once at a time.
func (s *server) run(ctx context.Context, machine, id, dir, input, name string, args ...string) (string, error) {
	if machine != "" {
		return s.carry(ctx, machine, id, dir, input, name, args)
	}
	command := exec.CommandContext(ctx, name, args...)
	command.Dir, command.Stdin = dir, strings.NewReader(input)
	// A worker, a repository's CI script and any tool they run go without hq's secrets.
	command.Env = slices.DeleteFunc(os.Environ(), func(variable string) bool {
		key, _, _ := strings.Cut(variable, "=")
		programs, secret := given[key]
		return secret && !slices.Contains(programs, name)
	})
	// The whole process group is stopped: a tool the command started would outlive it and hold the output pipe open.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGTERM) }
	command.WaitDelay = time.Second
	printed, err := command.Output()
	if ctx.Err() != nil && command.Process != nil {
		// A tool that ignored the request to stop is still in the group.
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	// What the command printed to its error output says why it failed, when it printed anything.
	var exit *exec.ExitError
	if errors.As(err, &exit) && strings.TrimSpace(string(exit.Stderr)) != "" {
		return string(printed), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return string(printed), fmt.Errorf("%s: %w", name, err)
	}
	return string(printed), nil
}

// carry has the runner on machine run one command, and returns what it printed there.
func (s *server) carry(ctx context.Context, machine, id, dir, input, name string, args []string) (string, error) {
	if s.temporal == nil {
		return "", fmt.Errorf("hq is not set up to run work on other machines, so it cannot reach %s. "+
			"To set it up, follow Tasks on another machine in hq's README", machine)
	}
	// A command no runner took never ran, so it is started again while ctx and hq last: a machine that is off is
	// waited for.
	for untaken := false; ; {
		// A second start under one id joins the first and reads its result, so a worker that outlived the hq that
		// started it is never doubled. The signal does nothing but leave a record of each join in the workflow's history.
		started, err := s.temporal.SignalWithStartWorkflow(
			ctx,
			cmp.Or(id, uuid.New().String()),
			joined,
			nil,
			client.StartWorkflowOptions{TaskQueue: hub},
			carried,
			machine,
			command{Dir: dir, Input: input, Name: name, Args: args},
		)
		var done outcome
		var late *temporal.TimeoutError
		if err == nil {
			err = started.Get(ctx, &done)
			untaken = false
			// The client can report ctx's deadline a moment before ctx itself is done.
			if deadline, set := ctx.Deadline(); err != nil && set && !time.Now().Before(deadline) {
				<-ctx.Done()
			}
			// When hq itself stops, a worker's turn is left running on its machine: the next hq joins it under its id.
			if ctx.Err() != nil && (id == "" || s.ctx.Err() == nil) {
				untaken = s.halt(ctx, started)
			}
		}
		if errors.As(err, &late) && late.TimeoutType() == enums.TIMEOUT_TYPE_SCHEDULE_TO_START {
			untaken = true
			s.mu.Lock()
			s.untaken[machine] = time.Now()
			s.mu.Unlock()
			if ctx.Err() == nil && s.ctx.Err() == nil {
				continue
			}
		}
		switch {
		case err != nil && untaken:
			return "", fmt.Errorf("%w on %s took the command. Start hq's runner there, "+
				"as Tasks on another machine in hq's README says", errNoRunner, machine)
		case err != nil:
			return "", fmt.Errorf("%s on %s: %w", name, machine, err)
		case done.Failure != "":
			return done.Printed, errors.New(done.Failure)
		}
		return done.Printed, nil
	}
}

// halt stops a command on its machine once ctx has ended, and waits for it: its worker must not write on after
// its task has gone. It tells whether no runner had taken the command.
func (s *server) halt(ctx context.Context, started client.WorkflowRun) bool {
	untaken := false
	grace, release := context.WithTimeout(context.WithoutCancel(ctx), unanswered)
	described, err := s.temporal.DescribeWorkflow(grace, started.GetID(), started.GetRunID())
	if err == nil {
		pending := described.RawResponse.GetPendingActivities()
		untaken = len(pending) == 1 && pending[0].GetState() == enums.PENDING_ACTIVITY_STATE_SCHEDULED
	}
	_ = s.temporal.CancelWorkflow(grace, started.GetID(), "")
	// A wait for a runner that ran out just before ctx did leaves no activity pending, and was untaken too.
	var late *temporal.TimeoutError
	waited := started.Get(grace, nil)
	if errors.As(waited, &late) && late.TimeoutType() == enums.TIMEOUT_TYPE_SCHEDULE_TO_START {
		untaken = true
	}
	release()
	return untaken
}

// claude runs one headless Claude Code turn in dir, with the prompt on stdin, and decodes its typed result. It also
// returns what the run used. A killed claude is run again, up to attempts in all; the error says how many were tried.
func (s *server) claude(
	ctx context.Context, machine, id, dir, prompt, schema string, result any, flags ...string,
) (spend, error) {
	for attempt := 1; ; attempt++ {
		began := time.Now()
		// Without --strict-mcp-config every turn would load the account's MCP tool schemas, hundreds of thousands of tokens.
		printed, failed := s.run(ctx, machine, id, dir, prompt, "claude", slices.Concat([]string{
			"-p", "--strict-mcp-config", "--permission-prompts", "none",
			"--output-format", "stream-json", "--verbose", "--json-schema", schema,
		}, flags)...)
		// The last line is the run's result. The lines before it hold what Claude Code said of the usage limits as
		// the run went.
		lines := strings.Split(strings.TrimSpace(printed), "\n")
		spent, refused := limits(lines[:len(lines)-1])
		var turn struct {
			Failed bool            `json:"is_error"`
			Ended  string          `json:"subtype"`
			Text   string          `json:"result"`
			Cost   float64         `json:"total_cost_usd"`
			Typed  json.RawMessage `json:"structured_output"`
			Ends   string          `json:"credential_expires_at"`
		}
		// The output is read before the exit status: a run stopped at its budget fails and still says what it spent.
		err := json.Unmarshal([]byte(lines[len(lines)-1]), &turn)
		// The sign-in on hq's own machine ends on a date use does not move. The user hears of each date once, inside
		// the notice: its push is kept in the store, so a restart does not send it again.
		ends, unread := time.Parse(time.RFC3339, turn.Ends)
		if unread == nil && machine == "" {
			told := entry{ID: "sign-in-" + digest(turn.Ends), Repo: "hq", Kind: "sign-in", Created: time.Now().UTC(),
				Subject: "The Claude sign-in on hq's machine ends " + when(ends) + ": can you sign in again before then?"}
			s.mu.Lock()
			s.signIn = ends
			_, untold := load(s.asks, told.ID)
			warn := time.Until(ends) <= signInNotice && untold != nil && write(s.asks, told) == nil
			s.mu.Unlock()
			if warn {
				s.push(ctx, told, told.Subject)
			}
		}
		spent.Dollars, spent.Began = turn.Cost, began
		// Another machine may be signed in to another account, whose meter says nothing of this one's limit.
		if machine != "" && machine != s.pool && machine != s.brain {
			spent.Meter = nil
		}
		// A resumed session's cost counts its earlier runs, so its caller measures what this run alone cost.
		if !slices.Contains(flags, resumeFlag) {
			s.mu.Lock()
			s.measure(spent, spent.Dollars)
			s.mu.Unlock()
		}
		// A refusal is the run's only when the run failed. One that went on past it was answered after all.
		if failed != nil || err != nil || turn.Failed {
			spent.Refused = refused
		}
		switch {
		case failed != nil && err == nil && turn.Ended == overBudget:
			return spent, errBudget
		// A run cut at its turn limit has no result, whatever its exit status.
		case err == nil && turn.Ended == overTurns:
			return spent, errTurns
		case !killed(failed) || !spent.Refused.IsZero() || ctx.Err() != nil:
		case attempt == attempts:
			return spent, fmt.Errorf("claude was killed each of the %d times it was tried: %w", attempts, failed)
		case rest(ctx, pause):
			continue
		}
		switch {
		case failed != nil:
			return spent, failed
		case err != nil:
			return spent, fmt.Errorf("read claude output: %w", err)
		case turn.Failed || len(turn.Typed) == 0 || string(turn.Typed) == "null":
			return spent, fmt.Errorf("claude gave no typed result: %s", turn.Text)
		}
		err = json.Unmarshal(turn.Typed, result)
		if err != nil {
			return spent, fmt.Errorf("read claude result: %w", err)
		}
		return spent, nil
	}
}

// limits reads what Claude Code said of the usage limits as a run went: when the week ends and how much of it was used
// as the run read it, and for a limit that refused the run, when it resets.
func limits(events []string) (spend, time.Time) {
	var spent spend
	var refused time.Time
	whole := true
	for _, line := range events {
		var event struct {
			Type string `json:"type"`
			Info struct {
				Status  string `json:"status"`
				Resets  int64  `json:"resetsAt"`
				Windows struct {
					Week *struct {
						Used   float64 `json:"utilization"`
						Resets int64   `json:"resetsAt"`
					} `json:"seven_day"`
				} `json:"unifiedWindows"`
			} `json:"rate_limit_info"`
		}
		if json.Unmarshal([]byte(line), &event) != nil || event.Type != "rate_limit_event" {
			continue
		}
		if event.Info.Status == "rejected" && event.Info.Resets > 0 {
			refused = time.Unix(event.Info.Resets, 0).UTC()
		}
		if week := event.Info.Windows.Week; week != nil {
			ends := time.Unix(week.Resets, 0).UTC()
			switch {
			case spent.Week.IsZero():
				spent.Meter = &meter{First: week.Used}
			// A run that went on past its week's end spent dollars in two weeks, which it cannot tell apart.
			case !ends.Equal(spent.Week):
				whole = false
			}
			spent.Week, spent.Meter.Last = ends, week.Used
		}
	}
	if !whole {
		spent.Meter = nil
	}
	return spent, refused
}

// weekFile holds, in the store, what hq has measured of the weekly limit in the week that ends last.
const weekFile = "week.json"

// gauge is what hq has measured of the weekly limit in the week that ends at Week: the dollars of its runs that began
// at each whole percent of the meter, the highest reading and when it came, and the limit measured before a fall.
type gauge struct {
	Week time.Time `json:"week"`
	// Since is when the meter was last seen to fall: only a run that began after it counts.
	Since  time.Time       `json:"since"`
	Spent  map[int]float64 `json:"spent"`
	Latest float64         `json:"latest"`
	Read   time.Time       `json:"read"`
	Floor  float64         `json:"floor"`
}

// slack is the least a reading of the meter must fall by to show that it fell, past float error and rounding.
const slack = 0.005

// limit is the week's limit in dollars: the most, over each percent a run began at, of the dollars of runs that began
// there or later per what the meter can have moved since, rounding included. Zero before any run was measured.
func (g gauge) limit() float64 {
	best, dollars := g.Floor, 0.0
	// Summed from the top in one order, so the same measure always gives the same limit to the last digit.
	for _, from := range slices.Backward(slices.Sorted(maps.Keys(g.Spent))) {
		dollars += g.Spent[from]
		best = max(best, dollars/(g.Latest-float64(from)/100+0.01))
	}
	return best
}

// add counts one run in the measure, at now. A meter that fell, as a reset or a raise of the limit makes it, starts the
// measure again from there, with what was measured before as its floor.
func (g gauge) add(spent spend, dollars float64, now time.Time) gauge {
	switch {
	case spent.Week.After(g.Week):
		g = gauge{Week: spent.Week}
	case spent.Week.Before(g.Week) || spent.Began.Before(g.Since):
		return g
	}
	read := *spent.Meter
	// Within a week the meter only climbs. A run that read it lower than it read it first, or than a reading taken
	// before the run began, saw it fall.
	if read.Last < read.First-slack || spent.Began.After(g.Read) && read.First < g.Latest-slack {
		return gauge{Week: g.Week, Since: now, Latest: read.Last, Read: now, Floor: g.limit()}
	}
	if g.Spent == nil {
		g.Spent = map[int]float64{}
	}
	// A reading of 0.29 is 28.999... in floating point, so a hair is added before it is cut to its whole percent.
	g.Spent[int(math.Floor(read.First*100+1e-6))] += dollars
	if top := max(read.First, read.Last); top > g.Latest {
		g.Latest, g.Read = top, now
	}
	return g
}

// gauged reads what hq has measured of the weekly limit. A store with no measure yet has measured nothing.
func (s *server) gauged() (gauge, error) {
	var week gauge
	data, err := os.ReadFile(filepath.Join(filepath.Dir(s.chat), weekFile))
	if errors.Is(err, fs.ErrNotExist) {
		return week, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &week)
	}
	if err != nil {
		return gauge{}, fmt.Errorf("read the measure of the weekly limit: %w", err)
	}
	return week, nil
}

// measure counts dollars that one run of hq's cost in its measure of the week's limit, and frees the tasks that
// waited for a share the measure has grown past. The caller holds the lock.
func (s *server) measure(spent spend, dollars float64) {
	if spent.Meter == nil || dollars <= 0 {
		return
	}
	week, err := s.gauged()
	// A measure the disk would not give is left for the next run. One that does not decode is started again.
	var unread *fs.PathError
	if errors.As(err, &unread) {
		return
	}
	before := week.limit()
	week = week.add(spent, dollars, time.Now().UTC())
	data, _ := json.Marshal(week)
	// A run that could not be stored is left out of the measure, which only makes the limit smaller.
	if replace(filepath.Join(filepath.Dir(s.chat), weekFile), data) != nil || week.limit() <= before {
		return
	}
	tasks, err := answered(s.tasks)
	if err != nil {
		return
	}
	held := slices.DeleteFunc(slices.Clone(tasks), func(task entry) bool {
		return !task.Answered.IsZero() || !task.Start.After(time.Now())
	})
	for _, dir := range dirs(held) {
		_ = s.renew(tasks, dir)
	}
	s.hand()
	s.touch()
}

// killed tells whether err is that of a claude stopped by a signal rather than one that failed of itself.
func killed(err error) bool {
	return err != nil && strings.Contains(err.Error(), "exit status 143")
}

// rest waits span, and tells whether ctx is still live after it. It returns false at once when ctx is already done.
func rest(ctx context.Context, span time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case <-time.After(span):
		return true
	case <-ctx.Done():
		return false
	}
}
