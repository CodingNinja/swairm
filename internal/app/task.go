package app

import (
	"os"
	"path/filepath"
	"strings"
)

// A fixed first message for the agents whose task differs each time (decision 0066). An agent's start (its tools,
// the system prompt with its role, the instruction files, then its task) is read from the prompt cache only when it
// is, byte for byte, a start another agent sent within the hour: the cache is marked at the end of the first
// message, not before the task in it. A reviewer's task is always the same sentence, and most reviewers started
// wholly from cache. An answerer's task is its question and an investigator's is what the watcher found, so every
// one of them stored its whole start again, at twice the price of input, minutes after the last one in the same
// folder: none of 305 answerers shared more than the tools and the fixed part of the system prompt. These roles now
// get one first message, the same for all of them, and fetch the task with `swairm task`: the start is shared and
// only the task is new. It costs one short call.

// taskPrompt is that first message. Changing it, or a role's prompt, costs one stored start: the next agent's.
const taskPrompt = "Run `swairm task` now: it prints your task. Do what it says."

// fetchesTask: the roles that fetch their task. They run in the main checkout with a fixed role prompt, so only the
// task differed between two of them. A builder's folder is its own, and Claude Code names it right after the first
// message: a fetch would share nothing and cost it a call, so what builders have in common goes in their system
// prompt instead (instructions.go). A reviewer's and a coordinator's task is fixed already.
func fetchesTask(role string) bool { return role == "answerer" || role == "investigator" }

func (r *Repo) taskFile(agent string) string { return r.p("agents", agent+".task") }

// cmdTask prints the task of the agent that runs it: the one the daemon wrote when it started SWAIRM_AGENT.
func cmdTask(e *Env, r *Repo) int {
	name := os.Getenv("SWAIRM_AGENT")
	if name == "" || name != filepath.Base(name) {
		e.say("ERROR no task: only an agent the daemon started has one")
		return 1
	}
	b, err := os.ReadFile(r.taskFile(name))
	if err != nil {
		e.say("ERROR no task for %s", name)
		return 1
	}
	e.say("%s", strings.TrimSpace(string(b)))
	return 0
}
