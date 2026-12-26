// Package app is the whole swairm tool: one command, state as JSON files in the git common dir.
package app

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"strings"
)

var Version = "dev"

// Env is what a command runs with; tests replace Out and Cwd.
type Env struct {
	Out io.Writer
	In  io.Reader // stdin; nil means os.Stdin (tests set it)
	Cwd string
	As  string // identity: a ticket id, a role, or "human"
	By  string // who a ticket's dates name for what this command does, when not who As says (the daemon: "swairm")
	// holdStart: start leaves its start mark for the caller to drop once the builder runs (the daemon's fill).
	holdStart bool
	// lent: start --next takes only a ticket a waiting builder lends its lane to (wait.go's lentTo), beside full lanes.
	lent bool
	// leave: start --next takes none of these tickets: they are on their way to another machine (spread.go).
	leave map[string]bool
}

func (e *Env) in() io.Reader {
	if e.In != nil {
		return e.In
	}
	return os.Stdin
}

func (e *Env) say(format string, a ...any) { fmt.Fprintf(e.Out, format+"\n", a...) }

func (e *Env) fail(err error) int {
	e.say("ERROR %v", err)
	return 1
}

func (e *Env) usage(s string) int {
	e.say("usage: swairm %s", s)
	return 2
}

// help: every command, one group per label with its indented lines under it. A line stays within helpWidth: agents
// cut long lines when they read them, and a command at the end of a 325-character line was cut off, so an agent
// concluded swairm could not schedule tickets and built its own timer (help_test.go).
const help = `swairm: many agents, one repository. Run 'swairm role <name>' once and follow it.
Work     start <id>|--next · save "note" · done [--for MIN] ["summary"] · review <id> [accept|bounce "why"]
Tickets  ticket new [--follow-up]|import|list|show|set|export|schema (a ticket file's keys) · epic new|list|set
         ticket search <words> (what exists, in any state)
When     schedule <reset|landed:ID|03:00|2h|2026-12-24T09:00> <id:X epic:E label:L ...> (hold them, start then)
         schedule (what is scheduled) · schedule off · schedule reset-at T (when the usage limit resets)
         focus [epic:E label:L ...|off [terms]] (the owner's: these start before other ready work)
Talk     msg <to> "text" · ask <to> "question" [--default "x"] · answer <n> [--replace] "text" · inbox
         confirm <n> · followup <n> "text"
Wait     wait [--for MIN] <landed:ID|ticket:ID|answer:N|settled:N|msg|question:ROLE|job:NAME|free:PATH|ready>...
Run      run [--heavy] [--quiet] [--daemon] [--name N] [--desc "markdown"] [--for MIN] [--bg] -- <command>
         run --name N --desc "..." · run --stop N · run --now N (the owner's) · jobs [--all]
See      status · board · role builder|reviewer|conductor|planner
         activity [--since 7d] [--all] (CSV of where the time went)
         tokens [--since 7d] [--all] [--runs] (CSV of what each agent run used)
Agents   conduct on [--lanes N] | off: the daemon runs builders, reviewers, answerers and a coordinator
         (on by itself once tickets exist)
Machine  install · uninstall · daemon [--status|--stop] · board [--open] · mcp [--new|off|--stdio] (for a remote agent)
         rc [on|off] (control swairm from claude.ai or the Claude app)
         pair [CODE [ADDRESS]] · machines [forget NAME] (the machines that can build for this one)
         send <machine> [<terms>] (it builds this project, or the part the terms pick) · send here [<machine>] [--lost]
         init (runs swairm.json's init here: it sets this machine up for the project; send runs it on arrival)
Upkeep   gate · doctor [--fix | --ignore <id> | --ignored] · config [key[=value]...] (settings in effect; set one)
         help config (what each setting means) · help <command> (that command's lines)
The owner's session needs no --as: it is a front end and never waits. <to> is a ticket, a role, all, or human.`

// helpWidth: the longest a help line may be, in characters.
const helpWidth = 120

// helpFor is the help's groups that name cmd, each with its indented lines; the whole help when none does.
func helpFor(cmd string) string {
	var out, group []string
	hit := false
	flush := func() {
		if hit {
			out = append(out, group...)
		}
		group, hit = nil, false
	}
	for _, l := range strings.Split(help, "\n") {
		if !strings.HasPrefix(l, " ") {
			flush()
		}
		group = append(group, l)
		hit = hit || strings.Contains(" "+l+" ", " "+cmd+" ")
	}
	flush()
	if len(out) == 0 {
		return help
	}
	return strings.Join(out, "\n")
}

// Main runs one swairm command and returns its exit code.
func Main(args []string) int {
	cwd, _ := os.Getwd()
	e := &Env{Out: os.Stdout, Cwd: cwd, As: os.Getenv("SWAIRM_AS")}
	return Run(e, args)
}

// Run is Main with an explicit environment (tests call it directly).
func Run(e *Env, args []string) int {
	// --as may appear anywhere before a "--".
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if args[i] == "--as" && i+1 < len(args) {
			e.As = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	args = rest
	if len(args) == 2 && args[0] == "help" && args[1] == "config" {
		e.say("%s", configHelp)
		return 0
	}
	if len(args) == 2 && args[0] == "help" {
		e.say("%s", helpFor(args[1]))
		return 0
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		e.say("%s", help)
		return 0
	}
	cmd, args := args[0], args[1:]
	for _, a := range args { // --help anywhere before "--" shows the command's lines and does nothing else
		if a == "--" {
			break
		}
		if a == "--help" || a == "-h" {
			if u := ticketUsage[args[0]]; cmd == "ticket" && u != "" { // a ticket command's own usage, with its keys
				e.say("usage: swairm %s", u)
				return 0
			}
			e.say("%s", helpFor(cmd))
			return 0
		}
	}
	switch cmd {
	case "version", "--version":
		e.say("swairm %s", Version)
		return 0
	case "role":
		return cmdRole(e, args)
	case "activity": // a read for the owner: no registering, and --all works outside a repository
		return cmdActivity(e, args)
	case "tokens": // the same
		return cmdTokens(e, args)
	case "_job":
		return cmdJobChild(args)
	case "board":
		return cmdBoard(e, args)
	case "daemon":
		return cmdDaemon(e, args)
	case "install":
		return cmdInstall(e, args)
	case "uninstall":
		return cmdUninstall(e, args)
	case "mcp":
		return cmdMCP(e, args)
	case "rc":
		return cmdRC(e, args)
	case "_rc": // a hook of a Remote Control session: it prints nothing, and starts no daemon
		return cmdRCHook(e, args)
	case "pair":
		return cmdPair(e, args)
	case "machines":
		return cmdMachines(e, args)
	}
	r, err := openRepo(e.Cwd)
	if err != nil {
		if cmd == "_hook" { // a hook never disturbs the agent's tool call
			return 0
		}
		if cmd == "doctor" {
			return cmdDoctor(e, nil, args)
		}
		if cmd == "config" { // outside a repository: the machine's settings
			return cmdConfig(e, nil, args)
		}
		return e.fail(err)
	}
	if cmd == "_checks" {
		return cmdChecks(e, r, args)
	}
	if cmd == "_hook" { // after every tool call of a daemon agent: no registering, no daemon check
		return cmdHook(e, r, args)
	}
	r.register()
	ensureDaemon()
	awayHere := false
	if a, ok := r.away(); ok { // built on another machine: the swarm's commands run there (away.go)
		if code, done := e.awayRoute(r, a, cmd, args); done {
			return code
		}
		awayHere = true
	}
	if m, ok := r.moving(); ok && cmd != "status" && cmd != "send" { // what it changed now would be left behind
		e.say("MOVING %s is on its way to %s: run this again in a minute", r.Name(), m.To)
		return 1
	}
	who := e.identity(r)
	r.By = cmp.Or(e.By, actorName(who))
	// A command of the machine a part is built for: its roles are not this machine's, so it neither counts as the
	// conductor here nor reads anyone's messages.
	_, forPart := r.partGuest()
	forPart = forPart && os.Getenv("SWAIRM_FORWARDED") != ""
	if !forPart {
		r.conductorSeen(who)
	}
	if r.Ticket != "" && who == r.Ticket {
		r.touch(who)
	}
	// Unread messages first, so nobody misses coordination. wait and inbox print their own.
	// An anonymous session in the main checkout ("main") is the owner's front end: it has no inbox, so it never
	// eats anyone's messages, and it only hears how many questions wait for the owner.
	if cmd != "wait" && cmd != "inbox" && !awayHere && !forPart { // an away checkout holds no messages: they are where it is built
		if who == "main" {
			r.ownerBanner(e)
		} else {
			r.banner(e, who)
		}
	}
	if code, done := e.partRoute(r, who, cmd, args); done { // about a ticket another machine builds (partfollow.go)
		return code
	}
	switch cmd {
	case "ticket", "tickets":
		return cmdTicket(e, r, args)
	case "epic", "epics":
		return cmdEpic(e, r, args)
	case "focus":
		return cmdFocus(e, r, who, args)
	case "schedule":
		return cmdSchedule(e, r, who, args)
	case "start":
		return cmdStart(e, r, args)
	case "save":
		return cmdSave(e, r, args)
	case "done":
		return cmdDone(e, r, args)
	case "review":
		return cmdReview(e, r, args)
	case "msg":
		return cmdMsg(e, r, who, args)
	case "ask":
		return cmdAsk(e, r, who, args)
	case "answer":
		return cmdAnswer(e, r, who, args)
	case "confirm":
		return cmdConfirm(e, r, who, args)
	case "followup":
		return cmdFollowup(e, r, who, args)
	case "notify-reply":
		return cmdNotifyReply(e, r, args)
	case "inbox":
		return cmdInbox(e, r, who, args)
	case "task":
		return cmdTask(e, r)
	case "wait":
		return cmdWait(e, r, who, args)
	case "run":
		return cmdRun(e, r, who, args)
	case "jobs":
		return cmdJobs(e, r, args)
	case "status":
		return cmdStatus(e, r, args)
	case "gate":
		return cmdGate(e, r, args)
	case "doctor":
		return cmdDoctor(e, r, args)
	case "conduct":
		return cmdConduct(e, r, args)
	case "config":
		return cmdConfig(e, r, args)
	case "send":
		return cmdSend(e, r, args)
	case "init":
		return cmdInit(e, r, who, args)
	}
	e.say("unknown command %q\n%s", cmd, help)
	return 2
}

// identity: --as / SWAIRM_AS, else the ticket of the worktree we are in, else "main" (anonymous).
func (e *Env) identity(r *Repo) string {
	if e.As != "" {
		return strings.ToLower(e.As)
	}
	if r.Ticket != "" {
		return r.Ticket
	}
	return "main"
}
