package judge_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smantic/hq/judge"
)

// The user's commandments, as the judge fetches them.
const commandments = "1. **Do the whole thing, and only the thing.**\n"

// A checklist turn's answer, and a verdict that marks both of its items met.
const (
	listed   = `{"criteria":["Greets the world","Says goodbye"]}`
	followed = `{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,` +
		`"why":"hello.txt greets the world and says goodbye.","criteria":[{"criterion":"a","met":true},{"criterion":"b","met":true}]}`
)

// The lines of a session's record that tell the session what the user asked: a turn typed and the project's rules.
var asked = []string{
	`{"type":"attachment","attachment":{"type":"instructions","files":[{"path":"/work/CLAUDE.md","type":"Project","content":"Commit titles start with greet:"}]}}`,
	`{"type":"user","message":{"role":"user","content":"Make hello.txt greet the world, then say goodbye."}}`,
}

func TestJudgeReadsOnlyWhatTheUserSentTheSession(t *testing.T) {
	session(t,
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"<session-context>Context Claude Code added</session-context>"}}`,
		`{"type":"attachment","attachment":{"type":"instructions","files":[{"path":"/work/CLAUDE.md","type":"Project","content":"Commit titles start with greet:"}]}}`,
		`{"type":"user","message":{"role":"user","content":"Make hello.txt greet the world."}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Done, and every test passes."}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Output of a tool"}]}}`,
		`{"type":"attachment","attachment":{"type":"queued_command","prompt":"Also make it say goodbye.","commandMode":"prompt","origin":{"kind":"human"}}}`,
		`{"type":"attachment","attachment":{"type":"queued_command","prompt":"<agent-message from=\"a1\">A subagent's report</agent-message>","commandMode":"prompt","isMeta":true,"origin":{"kind":"peer"}}}`,
		// A project's coordinator relays the user's messages in its project chat, copied by the server, with notes of its own.
		`{"type":"user","isMeta":true,"origin":{"kind":"task-notification","subkind":"projects-relay"},`+
			`"message":{"role":"user","content":"<relay><cited author=\"user\">Say it twice.</cited><note>The coordinator's note</note></relay>"},`+
			`"hearthRelayRows":[{"id":"cmsg_1","author_kind":"owner","author_role":"owner","where":"timeline","own_words":true,"text":"Say it twice."},`+
			`{"id":"cmsg_2","author_kind":"agent","where":"timeline","text":"An agent's question"}]}`,
		`{"type":"attachment","attachment":{"type":"queued_command","prompt":"<relay><cited author=\"user\">Yes, in capitals.</cited><note>The coordinator's queued note</note></relay>",`+
			`"commandMode":"prompt","isMeta":true,"origin":{"kind":"task-notification","subkind":"projects-relay"},`+
			`"hearthRelayRows":[{"id":"cmsg_3","author_kind":"agent","where":"timeline","text":"An agent's proposal"},`+
			`{"id":"cmsg_4","author_kind":"owner","author_role":"owner","where":"timeline","text":"Yes, in capitals."}]}}`,
		`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":"The session's summary of itself"}}`,
		`{"type":"user","isSidechain":true,"message":{"role":"user","content":"A subagent's own task"}}`,
		`{"type":"attachment","attachment":{"type":"instructions","files":[{"path":"/work/CLAUDE.md","type":"Project","content":"Commit titles start with greet:"}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Keep it to one line."}]}}`,
	)
	// Claude Code may still be writing the record's last line.
	record, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude", "projects", "*", "*.jsonl"))
	require.NoError(t, err)
	require.Len(t, record, 1)
	unfinished, err := os.OpenFile(record[0], os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = unfinished.WriteString(`{"type":"user","message":{"role":"user","content":"A line half writ`)
	require.NoError(t, err)
	require.NoError(t, unfinished.Close())
	repository(t)
	change(t, "hello.txt", "Hello, world. Goodbye.\n")
	runs := fake(t, listed, followed)

	code, out, _ := ask(t, served(t, commandments))

	assert.Equal(t, 0, code)
	assert.Contains(t, out, "Your instructions were followed.")
	list, verdict := prompt(t, runs, 0), prompt(t, runs, 1)
	for _, handed := range []string{list, verdict} {
		sent := []int{
			strings.Index(handed, "Make hello.txt greet the world."),
			strings.Index(handed, "Also make it say goodbye."),
			strings.Index(handed, "Say it twice."),
			strings.Index(handed, "Yes, in capitals."),
			strings.Index(handed, "Keep it to one line."),
		}
		assert.NotContains(t, sent, -1)
		assert.IsIncreasing(t, sent)
		assert.Equal(t, 1, strings.Count(handed, "Commit titles start with greet:"))
		for _, unsent := range []string{
			"Context Claude Code added", "every test passes", "Output of a tool", "A subagent's report",
			"The session's summary of itself", "A subagent's own task", "A line half writ",
			"The coordinator's note", "An agent's question", "The coordinator's queued note", "An agent's proposal",
		} {
			assert.NotContains(t, handed, unsent)
		}
	}
	// The checklist is written from the user's words and the project's rules alone, never from the work.
	assert.NotContains(t, list, "Goodbye.")
	assert.NotContains(t, list, commandments)
	assert.Contains(t, verdict, commandments)
	assert.Contains(t, verdict, "- Greets the world\n- Says goodbye\n")
	assert.Contains(t, verdict, "+Hello, world. Goodbye.")
	// Both turns run with no tools, so neither can read the session's record or its account of the work.
	for at, rules := range []string{judge.ChecklistRules, judge.Rules} {
		given := flags(t, runs, at)
		for _, flag := range []string{"--model\nclaude-fable-5-2\n", "--tools\n\n", "--safe-mode\n", "--no-session-persistence\n"} {
			assert.Contains(t, given, flag)
		}
		assert.Contains(t, given, "--system-prompt\n"+rules+"\n")
	}
}

func TestJudgeReadsTheChangeSinceTheBranchLeftMain(t *testing.T) {
	session(t, asked...)
	moved(t, repository(t))
	change(t, "hello.txt", "Hello, world.\n")
	// A tracked file changed and a new file, both not yet committed, and a file git is told to ignore.
	require.NoError(t, os.WriteFile("notes.txt", []byte("A note not yet committed.\n"), 0o600))
	require.NoError(t, os.WriteFile("goodbye.txt", []byte("Goodbye.\n"), 0o600))
	require.NoError(t, os.WriteFile(".gitignore", []byte("scratch.txt\n"), 0o600))
	require.NoError(t, os.WriteFile("scratch.txt", []byte("A file git ignores.\n"), 0o600))
	runs := fake(t, listed, followed)

	code, _, _ := ask(t, served(t, commandments))

	assert.Equal(t, 0, code)
	verdict := prompt(t, runs, 1)
	for _, shown := range []string{"+Hello, world.", "+A note not yet committed.", "+Goodbye.", "+scratch.txt"} {
		assert.Contains(t, verdict, shown)
	}
	assert.NotContains(t, verdict, "The main branch moved on.")
	assert.NotContains(t, verdict, "A file git ignores.")
}

func TestJudgeFindsWhereAShallowCloneLeftMain(t *testing.T) {
	session(t, asked...)
	origin := repository(t)
	change(t, "hello.txt", "Hello, world.\n")
	git(t, "", "push", "--quiet", "origin", "work")
	moved(t, origin)
	// A clone of the branch alone, one commit deep, does not reach where it left the main branch.
	shallow := filepath.Join(t.TempDir(), "shallow")
	git(t, "", "clone", "--quiet", "--depth", "1", "--branch", "work", "file://"+origin, shallow)
	t.Chdir(shallow)
	runs := fake(t, listed, followed)

	code, _, _ := ask(t, served(t, commandments))

	assert.Equal(t, 0, code)
	verdict := prompt(t, runs, 1)
	assert.Contains(t, verdict, "+Hello, world.")
	assert.NotContains(t, verdict, "The main branch moved on.")
}

func TestJudgeMarksEachOfTheUsersInstructions(t *testing.T) {
	for _, test := range []struct {
		name     string
		verdict  string
		code     int
		shown    []string
		unshown  []string
		followed bool
	}{
		{
			name:    "every instruction followed",
			verdict: followed,
			code:    0,
			shown: []string{
				"Your instructions were followed.\nhello.txt greets the world and says goodbye.\n",
				"Followed: Greets the world\nFollowed: Says goodbye\n",
				"Not checked by the judge: whether the work builds and its tests pass.\n",
			},
			unshown: []string{"Not followed", "did not ask for", "risky"},
		},
		{
			name: "one instruction not followed",
			verdict: `{"meets":false,"nothing_extra":true,"low_risk":true,"certain":true,"why":"It never says goodbye.",` +
				`"criteria":[{"criterion":"a","met":true},{"criterion":"b","met":false}]}`,
			code:  1,
			shown: []string{"Not all of your instructions were followed.\nIt never says goodbye.\n", "Followed: Greets the world\nNot followed: Says goodbye\n"},
		},
		{
			name: "an instruction the judge gave no mark",
			verdict: `{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"It greets the world.",` +
				`"criteria":[{"criterion":"a","met":true}]}`,
			code:  1,
			shown: []string{"Not all of your instructions were followed.", "Not followed: Says goodbye\n"},
		},
		{
			name: "work that does more than was asked",
			verdict: `{"meets":true,"nothing_extra":false,"low_risk":true,"certain":true,"why":"It also adds a logo.",` +
				`"criteria":[{"criterion":"a","met":true},{"criterion":"b","met":true}]}`,
			code:  1,
			shown: []string{"Not all of your instructions were followed.", "The work also does something you did not ask for.\n"},
		},
		{
			name: "work the judge cannot tell from",
			verdict: `{"meets":true,"nothing_extra":true,"low_risk":true,"certain":false,"why":"The diff does not show the greeting's caller.",` +
				`"criteria":[{"criterion":"a","met":true},{"criterion":"b","met":true}]}`,
			code:  1,
			shown: []string{"The judge cannot tell from the work whether your instructions were followed.\nThe diff does not show the greeting's caller.\n"},
		},
		{
			name: "risky work that follows every instruction",
			verdict: `{"meets":true,"nothing_extra":true,"low_risk":false,"certain":true,"why":"It changes the sign-in.",` +
				`"criteria":[{"criterion":"a","met":true},{"criterion":"b","met":true}]}`,
			code:  0,
			shown: []string{"Your instructions were followed.", "The judge calls the work risky: a mistake in it would be costly to notice or to undo.\n"},
		},
		{
			name:    "a verdict with a part missing",
			verdict: `{"meets":true,"nothing_extra":true,"low_risk":true,"why":"It greets the world.","criteria":[]}`,
			code:    1,
			shown:   []string{"The judge gave no full verdict: It greets the world.\n"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			session(t, asked...)
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			fake(t, listed, test.verdict)

			code, out, _ := ask(t, served(t, commandments))

			assert.Equal(t, test.code, code)
			for _, shown := range test.shown {
				assert.Contains(t, out, shown)
			}
			for _, unshown := range test.unshown {
				assert.NotContains(t, out, unshown)
			}
		})
	}
}

func TestJudgeKeepsEachAnswerInItsHistory(t *testing.T) {
	session(t, asked...)
	repository(t)
	change(t, "hello.txt", "Hello, world. Goodbye.\n")
	runs := fake(t, listed, followed)

	code, out, _ := ask(t, served(t, commandments))

	assert.Equal(t, 0, code)
	assert.NotContains(t, out, "history")
	history := kept(t)
	require.Len(t, history, 2)
	var answer struct {
		Session   string   `json:"session"`
		Turns     int      `json:"turns"`
		Checklist []string `json:"checklist"`
		Rules     string   `json:"rules"`
		Agrees    *bool    `json:"agrees"`
		Verdict   struct {
			Meets *bool  `json:"meets"`
			Why   string `json:"why"`
		} `json:"verdict"`
	}
	var id string
	for name, content := range history {
		if found, has := strings.CutPrefix(name, "answers/"); has {
			id = strings.TrimSuffix(found, ".json")
			require.NoError(t, json.Unmarshal([]byte(content), &answer))
		}
	}
	assert.Equal(t, "5f0c6c1e-8a1b-4c2d-9e3f-0a1b2c3d4e5f", answer.Session)
	assert.Equal(t, 1, answer.Turns)
	assert.Equal(t, []string{"Greets the world", "Says goodbye"}, answer.Checklist)
	assert.Equal(t, judge.Version(judge.Rules), answer.Rules)
	assert.Nil(t, answer.Agrees)
	require.NotNil(t, answer.Verdict.Meets)
	assert.True(t, *answer.Verdict.Meets)
	assert.Equal(t, "hello.txt greets the world and says goodbye.", answer.Verdict.Why)
	// What the judge read is kept whole, so the case can be judged again.
	var message struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(history["prompts/"+id]), &message))
	require.Len(t, message.Message.Content, 1)
	assert.Equal(t, prompt(t, runs, 1), message.Message.Content[0].Text)
}

func TestJudgeLearnsWhatTheUserSaidOfItsLastAnswer(t *testing.T) {
	for _, test := range []struct {
		name   string
		says   string
		agrees *bool
		shown  bool
	}{
		{name: "the user says the answer was wrong", says: "wrong", agrees: new(false), shown: true},
		{name: "the user says the answer was right", says: "right", agrees: new(true)},
		{name: "the user says neither", says: "nothing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			session(t, asked...)
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			runs := fake(t, listed, followed)
			code, _, _ := ask(t, served(t, commandments))
			require.Equal(t, 0, code)
			said(t, `{"type":"user","message":{"role":"user","content":"The goodbye is missing, so it is not done."}}`)
			reply(t, runs, `{"says":"`+test.says+`"}`)

			code, _, _ = ask(t, served(t, commandments))

			assert.Equal(t, 0, code)
			// The reading turn is given the judge's last answer and only what the user wrote after it.
			read := prompt(t, runs, 2)
			assert.Contains(t, read, "Your instructions were followed.\nhello.txt greets the world and says goodbye.\n")
			assert.Contains(t, read, "The goodbye is missing, so it is not done.")
			assert.NotContains(t, read, "Make hello.txt greet the world")
			assert.Contains(t, flags(t, runs, 2), "--tools\n\n")
			first := earliest(t, kept(t))
			assert.Equal(t, test.agrees, first.Agrees)
			if test.agrees != nil {
				assert.Equal(t, "The goodbye is missing, so it is not done.", first.Words)
			}
			verdict := prompt(t, runs, 4)
			_, fenced, found := strings.Cut(verdict, "\nEarlier answers of a judge's that the user said were wrong, newest first, between two lines that read ")
			assert.Equal(t, test.shown, found)
			if test.shown {
				fence, cases, _ := strings.Cut(fenced, ":\n")
				assert.True(t, strings.HasPrefix(cases, fence+"\n- The checklist: Greets the world; Says goodbye\n"+
					"  The judge's answer: Your instructions were followed. hello.txt greets the world and says goodbye.\n"+
					"  Then the user wrote: The goodbye is missing, so it is not done.\n"+fence+"\n"))
			}
		})
	}
}

func TestJudgeKeepsNoHistoryOfWorkThatIsNotTheUsers(t *testing.T) {
	session(t, asked...)
	origin := repository(t)
	// The branch's own repository is someone else's, such as the user's employer's.
	alias(t, "https://github.com/employer/work", "file://"+origin)
	git(t, "", "remote", "set-url", "origin", "https://github.com/employer/work")
	change(t, "hello.txt", "Hello, world.\n")
	fake(t, listed, followed)

	code, out, _ := ask(t, served(t, commandments))

	assert.Equal(t, 0, code)
	assert.Contains(t, out, "The judge keeps no history of work in a repository that is not yours.\n")
	assert.Empty(t, kept(t))
}

func TestJudgeStillAnswersWhenItsHistoryCannotBeKept(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, history string)
		kept    int
	}{
		{
			name: "the history cannot be reached",
			prepare: func(t *testing.T, history string) {
				t.Helper()
				require.NoError(t, os.RemoveAll(history))
			},
		},
		{
			name: "the history refuses the first push, as when another session pushed first",
			prepare: func(t *testing.T, history string) {
				t.Helper()
				hook := filepath.Join(history, "hooks", "pre-receive")
				require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\n[ -e \"$GIT_DIR/refused\" ] && exit 0\n"+
					"touch \"$GIT_DIR/refused\"\nexit 1\n"), 0o700))
			},
			kept: 2,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			history := session(t, asked...)
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			fake(t, listed, followed)
			test.prepare(t, history)

			code, out, _ := ask(t, served(t, commandments))

			assert.Equal(t, 0, code)
			assert.Contains(t, out, "Your instructions were followed.")
			if test.kept == 0 {
				assert.Contains(t, out, "The judge kept no history this time: ")
				return
			}
			assert.NotContains(t, out, "history")
			assert.Len(t, kept(t), test.kept)
		})
	}
}

func TestJudgeReadsTheFilesNamedOutsideGit(t *testing.T) {
	session(t, asked...)
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("notes.md", []byte("# Notes\n\nHello, world.\n"), 0o600))
	picture := drawn(t, 2)
	require.NoError(t, os.WriteFile("shot.png", picture, 0o600))
	runs := fake(t, listed, followed)

	code, _, _ := ask(t, served(t, commandments), "notes.md", "shot.png")

	assert.Equal(t, 0, code)
	assert.Contains(t, flags(t, runs, 1), "--input-format\nstream-json\n")
	var message struct {
		Message struct {
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(prompt(t, runs, 1)), &message))
	parts := message.Message.Content
	require.Len(t, parts, 3)
	assert.Contains(t, parts[0].Text, "+Hello, world.")
	assert.Equal(t, "shot.png", parts[1].Text)
	assert.Equal(t, "image/png", parts[2].Source.MediaType)
	assert.Equal(t, base64.StdEncoding.EncodeToString(picture), parts[2].Source.Data)
	assert.NotContains(t, flags(t, runs, 0), "--input-format")
	// Work outside git is the user's own, and the judge keeps what it read, pictures and all.
	for name, content := range kept(t) {
		if strings.HasPrefix(name, "prompts/") {
			assert.Equal(t, prompt(t, runs, 1), content)
		}
	}
}

func TestJudgeOfWorkWithPicturesIsShownTheUsersGrades(t *testing.T) {
	session(t, asked...)
	// The user's rulings so far: on work that showed in pictures, on work that did not, and an answer not yet ruled on.
	clone := filepath.Join(t.TempDir(), "history")
	git(t, "", "clone", "--quiet", "https://github.com/smantic/judge-history", clone)
	require.NoError(t, os.MkdirAll(filepath.Join(clone, "answers"), 0o700))
	verdict := `{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"The page is blue.","criteria":[]}`
	for name, rest := range map[string]string{
		"20261220T100000Z-AAAAAAAA": `"shows":true,"agrees":false,"words":"Too grey."`,
		"20261221T100000Z-BBBBBBBB": `"agrees":true,"words":"Thanks."`,
		"20261222T100000Z-CCCCCCCC": `"shows":true`,
	} {
		answer := `{"session":"other","turns":1,"checklist":[],"verdict":` + verdict + `,"rules":"r",` + rest + `}`
		require.NoError(t, os.WriteFile(filepath.Join(clone, "answers", name+".json"), []byte(answer), 0o600))
	}
	git(t, clone, "add", "answers")
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@localhost", "commit", "--quiet", "-m", "Rulings")
	git(t, clone, "push", "--quiet", "origin", "HEAD:main")
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("shot.png", drawn(t, 2), 0o600))
	runs := fake(t, listed, followed)

	code, _, _ := ask(t, served(t, commandments), "shot.png")

	assert.Equal(t, 0, code)
	var message struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(prompt(t, runs, 1)), &message))
	text := message.Message.Content[0].Text
	_, fenced, found := strings.Cut(text, "\nThe user's own grades of earlier changes that showed in pictures, newest first, "+
		"between two lines that read ")
	require.True(t, found)
	fence, graded, _ := strings.Cut(fenced, ":\n")
	// Only the ruling on work that showed is shown as a grade, with the user's words, between the turn's markers.
	assert.True(t, strings.HasPrefix(graded, fence+"\n- The checklist: none\n"+
		"  The judge's answer: Your instructions were followed. The page is blue.\n"+
		"  The user did not take the work as done, and wrote: Too grey.\n"+fence+"\n"))
	assert.NotContains(t, text, "Thanks.")
	// This answer is kept as one on work that showed.
	var shows []bool
	for name, content := range kept(t) {
		var answer struct {
			Session string `json:"session"`
			Shows   bool   `json:"shows"`
		}
		if strings.HasPrefix(name, "answers/") {
			require.NoError(t, json.Unmarshal([]byte(content), &answer))
		}
		if answer.Session == os.Getenv("CLAUDE_CODE_SESSION_ID") {
			shows = append(shows, answer.Shows)
		}
	}
	assert.Equal(t, []bool{true}, shows)
}

func TestJudgeSaysWhenItCannotJudge(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T) []string
		// principles is where the commandments are, past where they are served.
		principles string
		runs       int
	}{
		{"outside a Claude Code session", func(t *testing.T) []string {
			session(t, asked...)
			t.Setenv("CLAUDE_CODE_SESSION_ID", "")
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			return nil
		}, "", 0},
		{"a session with no record", func(t *testing.T) []string {
			session(t, asked...)
			t.Setenv("CLAUDE_CODE_SESSION_ID", "a0b1c2d3-0000-4000-8000-000000000000")
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			return nil
		}, "", 0},
		{"a record with nothing the user sent", func(t *testing.T) []string {
			session(t, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"All done."}]}}`)
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			return nil
		}, "", 0},
		{"commandments that cannot be read", func(t *testing.T) []string {
			session(t, asked...)
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			return nil
		}, "missing", 0},
		{"a branch with no change", func(t *testing.T) []string {
			session(t, asked...)
			repository(t)
			return nil
		}, "", 0},
		{"a directory outside git with no files named", func(t *testing.T) []string {
			session(t, asked...)
			t.Chdir(t.TempDir())
			return nil
		}, "", 0},
		{"a diff larger than the judge reads", func(t *testing.T) []string {
			session(t, asked...)
			repository(t)
			require.NoError(t, os.WriteFile("large.txt", bytes.Repeat([]byte("Hello, world.\n"), judge.Limit/14+1), 0o600))
			return nil
		}, "", 0},
		{"a picture larger than the judge reads", func(t *testing.T) []string {
			session(t, asked...)
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile("shot.png", drawn(t, judge.PictureSide+1), 0o600))
			return []string{"shot.png"}
		}, "", 0},
		{"a named file that is not there", func(t *testing.T) []string {
			session(t, asked...)
			t.Chdir(t.TempDir())
			return []string{"missing.md"}
		}, "", 0},
		{"a claude that fails", func(t *testing.T) []string {
			session(t, asked...)
			repository(t)
			change(t, "hello.txt", "Hello, world.\n")
			return nil
		}, "", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := test.prepare(t)
			runs := fake(t, "exit:1", "exit:1")

			code, out, errs := ask(t, served(t, commandments)+test.principles, args...)

			assert.Equal(t, 2, code)
			assert.Empty(t, out)
			assert.NotEmpty(t, errs)
			started, err := filepath.Glob(filepath.Join(runs, "prompt.*"))
			require.NoError(t, err)
			assert.Len(t, started, test.runs)
		})
	}
}

// ask runs the judge in the current directory with the user's commandments at address, and returns its exit code and
// what it printed.
func ask(t *testing.T, address string, args ...string) (int, string, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := judge.Run(t.Context(), args, judge.Options{Stdout: &out, Stderr: &errs, Principles: address})
	return code, out.String(), errs.String()
}

// session writes a Claude Code session's record, a line for each JSON value, and names it in the environment as Claude
// Code does. It returns the empty history of the test's own that git reaches at the history's address.
func session(t *testing.T, lines ...string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	id := "5f0c6c1e-8a1b-4c2d-9e3f-0a1b2c3d4e5f"
	t.Setenv("CLAUDE_CODE_SESSION_ID", id)
	folder := filepath.Join(home, ".claude", "projects", "-work")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	history := filepath.Join(t.TempDir(), "history.git")
	git(t, "", "init", "--quiet", "--bare", "--initial-branch", "main", history)
	alias(t, "https://github.com/smantic/judge-history", "file://"+history)
	return history
}

// said adds a line to the record of the session the test wrote, as when the user writes to it again.
func said(t *testing.T, line string) {
	t.Helper()
	record, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude", "projects", "*", "*.jsonl"))
	require.NoError(t, err)
	require.Len(t, record, 1)
	file, err := os.OpenFile(record[0], os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = file.WriteString(line + "\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

// alias has git reach address at base instead, in a git config of the test's own.
func alias(t *testing.T, address, base string) {
	t.Helper()
	config := os.Getenv("GIT_CONFIG_GLOBAL")
	if config == "" {
		config = filepath.Join(t.TempDir(), "gitconfig")
		t.Setenv("GIT_CONFIG_GLOBAL", config)
	}
	git(t, "", "config", "--file", config, "--add", "url."+base+".insteadOf", address)
}

// kept is each file the judge's history holds, by its path, as any reader of the history sees it.
func kept(t *testing.T) map[string]string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "history")
	git(t, "", "clone", "--quiet", "https://github.com/smantic/judge-history", clone)
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(clone, func(name string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.Contains(name, string(filepath.Separator)+".git"+string(filepath.Separator)) {
			return err
		}
		content, err := os.ReadFile(name)
		relative, _ := filepath.Rel(clone, name)
		files[filepath.ToSlash(relative)] = string(content)
		return err
	}))
	return files
}

// earliest is the first answer the history keeps, and what the user said of it.
func earliest(t *testing.T, history map[string]string) struct {
	Agrees *bool  `json:"agrees"`
	Words  string `json:"words"`
} {
	t.Helper()
	var first struct {
		Agrees *bool  `json:"agrees"`
		Words  string `json:"words"`
	}
	var names []string
	for name := range history {
		if strings.HasPrefix(name, "answers/") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	require.NotEmpty(t, names)
	require.NoError(t, json.Unmarshal([]byte(history[names[0]]), &first))
	return first
}

// repository makes an origin of the user's own whose main branch holds hello.txt and notes.txt, clones it onto a branch
// named work and moves into the clone. It returns the origin.
func repository(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Tester")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "tester@example.com")
	}
	origin, clone := filepath.Join(t.TempDir(), "origin.git"), filepath.Join(t.TempDir(), "clone")
	git(t, "", "init", "--quiet", "--bare", "--initial-branch", "main", origin)
	// The origin is the user's own repository on GitHub.
	alias(t, "https://github.com/smantic/work", "file://"+origin)
	git(t, "", "clone", "--quiet", "https://github.com/smantic/work", clone)
	t.Chdir(clone)
	require.NoError(t, os.WriteFile("hello.txt", []byte("Hello.\n"), 0o600))
	require.NoError(t, os.WriteFile("notes.txt", []byte("Notes.\n"), 0o600))
	git(t, "", "add", "hello.txt", "notes.txt")
	git(t, "", "commit", "--quiet", "-m", "Start")
	git(t, "", "push", "--quiet", "origin", "HEAD:main")
	git(t, "", "checkout", "--quiet", "-b", "work")
	return origin
}

// moved pushes a commit to origin's main branch, as when other work lands after a branch left it.
func moved(t *testing.T, origin string) {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	git(t, "", "clone", "--quiet", origin, other)
	require.NoError(t, os.WriteFile(filepath.Join(other, "main.txt"), []byte("The main branch moved on.\n"), 0o600))
	git(t, other, "add", "main.txt")
	git(t, other, "commit", "--quiet", "-m", "Move main on")
	git(t, other, "push", "--quiet", "origin", "main")
}

// change commits the file with this text on the branch checked out here.
func change(t *testing.T, name, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(name, []byte(text), 0o600))
	git(t, "", "add", name)
	git(t, "", "commit", "--quiet", "-m", "Change "+name)
}

// git runs git in dir, the current directory when it is empty, and fails the test if git does.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.CommandContext(t.Context(), "git", args...)
	command.Dir = dir
	printed, err := command.CombinedOutput()
	require.NoError(t, err, string(printed))
}

// served serves the user's commandments and returns where.
func served(t *testing.T, document string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(document))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/"
}

// fake puts a fake claude first on PATH and returns the folder of each run's prompt and flags, numbered from 0. The
// checklist's run prints checklist, the run that reads the user's reply what reply set, and any other verdict.
func fake(t *testing.T, checklist, verdict string) string {
	t.Helper()
	runs, bin := t.TempDir(), t.TempDir()
	for name, answer := range map[string]string{"checklist": checklist, "verdict": verdict, "reply": `{"says":"nothing"}`} {
		printed := answer
		if !strings.HasPrefix(answer, "exit:") {
			printed = `{"type":"system","subtype":"init"}` + "\n" +
				`{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":` + answer + "}\n"
		}
		require.NoError(t, os.WriteFile(filepath.Join(runs, name), []byte(printed), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+
		"runs="+strconv.Quote(runs)+"\n"+
		"n=0\n"+
		`while [ -e "$runs/prompt.$n" ]; do n=$((n+1)); done`+"\n"+
		`cat > "$runs/prompt.$n"`+"\n"+
		`printf '%s\n' "$@" > "$runs/flags.$n"`+"\n"+
		`answer="$runs/verdict"`+"\n"+
		`grep -qF "`+strings.TrimSpace(judge.ChecklistAsk)+`" "$runs/prompt.$n" && answer="$runs/checklist"`+"\n"+
		`grep -qF '"says"' "$runs/flags.$n" && answer="$runs/reply"`+"\n"+
		`first=$(head -n 1 "$answer")`+"\n"+
		`case "$first" in exit:*) echo "claude stopped" >&2; exit "${first#exit:}";; esac`+"\n"+
		`cat "$answer"`+"\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return runs
}

// reply sets what the fake claude's run that reads the user's reply prints, which says nothing at first. An answer of
// exit:<status> ends a run with that status.
func reply(t *testing.T, runs, answer string) {
	t.Helper()
	printed := `{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":` + answer + "}\n"
	require.NoError(t, os.WriteFile(filepath.Join(runs, "reply"), []byte(printed), 0o600))
}

// prompt is what the fake claude's run at that place was handed.
func prompt(t *testing.T, runs string, at int) string {
	t.Helper()
	handed, err := os.ReadFile(filepath.Join(runs, "prompt."+strconv.Itoa(at)))
	require.NoError(t, err)
	return string(handed)
}

// flags are the fake claude's flags for its run at that place, one to a line.
func flags(t *testing.T, runs string, at int) string {
	t.Helper()
	given, err := os.ReadFile(filepath.Join(runs, "flags."+strconv.Itoa(at)))
	require.NoError(t, err)
	return string(given)
}

// drawn is a PNG picture as wide as given and one pixel high.
func drawn(t *testing.T, width int) []byte {
	t.Helper()
	var picture bytes.Buffer
	require.NoError(t, png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, width, 1))))
	return picture.Bytes()
}
