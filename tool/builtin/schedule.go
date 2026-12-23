package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/igorrius/ganglion/event"
	"github.com/igorrius/ganglion/hostcmd"
	"github.com/igorrius/ganglion/schedule"
	"github.com/igorrius/ganglion/texts"
	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/tool/pending"
)

// Names of the schedule tools and of the quick actions on a listed job.
// Delete and Run now are both: a tool the model calls, which the owner
// confirms, and a button the owner presses.
const (
	toolCreate    = "schedule.create"
	toolList      = "schedule.list"
	ActionDetails = "schedule.details"
	ActionDelete  = "schedule.delete"
	ActionRunNow  = "schedule.run_now"
	// ActionDone is the Done button of a recurring reminder's message: a
	// quick action only, never a tool (ADR-0091).
	ActionDone = "schedule.done"
)

// Limits of what schedule.create takes.
const (
	// maxTextRunes caps a reminder's text or a task's instruction, so the
	// confirmation shows all of it.
	maxTextRunes = 1000
	// listButtonsTTL is how long the buttons of a listed job work.
	listButtonsTTL = 24 * time.Hour
	timeLayout     = "2006-01-02 15:04"
)

// hostPattern is a bare lower-case host name with at least one dot: no
// scheme, path, port or wildcard.
var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// errInvalid marks a schedule.create call whose arguments cannot become
// a job; the model reads why.
var errInvalid = errors.New("schedule.create: invalid")

// Jobs is the job store (schedule.Store).
type Jobs interface {
	Create(ctx context.Context, j schedule.Job) error
	Get(ctx context.Context, id string) (schedule.Job, error)
	List(ctx context.Context, owner string) ([]schedule.Job, error)
	Delete(ctx context.Context, id, owner, by string) error
}

// Runner runs a task outside its schedule (schedule.Scheduler); the same
// token is the same run.
type Runner interface {
	RunKey(ctx context.Context, id, owner, token string) error
}

// SpecFunc returns the spec of a registered tool; false for an unknown
// one. A grant may name only registered tools.
type SpecFunc func(name string) (tool.Spec, bool)

// Buttons stores quick-action buttons and asks the owner (tool/pending.Store).
type Buttons interface {
	AddButtons(ctx context.Context, bs ...pending.Button) error
	Ask(ctx context.Context, c tool.Call, question string) (string, error)
	Outgoing(ctx context.Context, id string) (event.Outgoing, error)
}

// Scheduling is what the schedule tools and their quick actions share
// (design section 5.3).
type Scheduling struct {
	Jobs    Jobs
	Runner  Runner
	Specs   SpecFunc
	Buttons Buttons
	Convs   Convs // who may receive a task's replies
	// Commands words the commands of a task's grant in its summary, as a
	// press on host.exec would see them (the *HostExec).
	Commands CommandQuestions
	Loc      *time.Location
	Now      func() time.Time
}

// createArgs are the arguments of schedule.create.
type createArgs struct {
	Kind  string     `json:"kind"`
	Cron  string     `json:"cron"`
	At    string     `json:"at"`
	Text  string     `json:"text"`
	Grant *grantArgs `json:"grant"`
}

type grantArgs struct {
	Tools    []string       `json:"tools"`
	Hosts    []string       `json:"hosts"`
	ReplyTo  string         `json:"reply_to"`
	Commands []tool.Command `json:"commands"`
}

// idArgs are the arguments of the tools and buttons on one job.
type idArgs struct {
	ID string `json:"id"`
}

// strictJSON decodes args into v and refuses unknown fields.
func strictJSON(args json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// jobID is the id of the job a call creates: its key in lower case, so a
// rerun of the approved call finds the job it made.
func jobID(c tool.Call) string { return strings.ToLower(c.TurnID) + "-" + strconv.Itoa(c.N) }

// job builds and checks the job a schedule.create call asks for. Every
// error wraps errInvalid, except a failed lookup of the reply target.
func (s Scheduling) job(ctx context.Context, c tool.Call) (schedule.Job, error) {
	var a createArgs
	if err := strictJSON(c.Args, &a); err != nil {
		return schedule.Job{}, fmt.Errorf("%w arguments: %w", errInvalid, err)
	}
	j := schedule.Job{ID: jobID(c), Owner: c.Principal, Conv: c.Conv, Transport: c.Transport, Kind: schedule.Kind(a.Kind),
		Text: strings.TrimSpace(a.Text), Created: s.Now()}
	if err := checkText(j); err != nil {
		return schedule.Job{}, err
	}
	if err := s.when(&j, a); err != nil {
		return schedule.Job{}, err
	}
	if err := s.grant(ctx, c, &j, a.Grant); err != nil {
		return schedule.Job{}, err
	}
	if err := s.unique(ctx, j); err != nil {
		return schedule.Job{}, err
	}
	return j, nil
}

// unique refuses a job that a live job of the same owner does already:
// the same conversation, kind, schedule and text, white space aside
// (ruling R31). A model that asks twice for one job gets no second
// question, and the fixed answer names the job it has. The job a rerun
// of this call created is not a duplicate.
func (s Scheduling) unique(ctx context.Context, j schedule.Job) error {
	live, err := s.Jobs.List(ctx, j.Owner)
	if err != nil {
		return fmt.Errorf("schedule.create: %w", err)
	}
	for _, o := range live {
		if o.ID != j.ID && !o.Deleted && sameJob(o, j) {
			return fmt.Errorf("schedule.create: job %s already does exactly this and is live; it was not created again", o.ID)
		}
	}
	return nil
}

// sameJob reports whether a and b do the same thing at the same times in
// the same conversation, comparing the cron and the text with white
// space collapsed.
func sameJob(a, b schedule.Job) bool {
	return a.Conv == b.Conv && a.Kind == b.Kind && oneSpace(a.Cron) == oneSpace(b.Cron) && a.At.Equal(b.At) &&
		oneSpace(a.Text) == oneSpace(b.Text)
}

// oneSpace is s with every run of white space one space, trimmed.
func oneSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// checkText checks the kind and the text.
func checkText(j schedule.Job) error {
	switch {
	case j.Kind != schedule.KindReminder && j.Kind != schedule.KindTask:
		return fmt.Errorf("%w: kind %q is neither reminder nor task", errInvalid, j.Kind)
	case j.Text == "":
		return fmt.Errorf("%w: the text is empty", errInvalid)
	case utf8.RuneCountInString(j.Text) > maxTextRunes:
		return fmt.Errorf("%w: the text is longer than %d characters", errInvalid, maxTextRunes)
	}
	return nil
}

// when sets the job's cron or time: exactly one, in the future.
func (s Scheduling) when(j *schedule.Job, a createArgs) error {
	cron, at := strings.TrimSpace(a.Cron), strings.TrimSpace(a.At)
	if (cron == "") == (at == "") {
		return fmt.Errorf("%w: give either cron or at", errInvalid)
	}
	now := s.Now()
	if cron != "" {
		spec, err := schedule.ParseCron(cron)
		if err != nil {
			return fmt.Errorf("%w: %w", errInvalid, err)
		}
		if spec.Next(now, s.Loc).IsZero() {
			return fmt.Errorf("%w: cron %q never comes", errInvalid, cron)
		}
		j.Cron = cron
		return nil
	}
	t, err := s.parseAt(at)
	if err != nil {
		return err
	}
	if !t.After(now) {
		return fmt.Errorf("%w: %s is in the past", errInvalid, t.In(s.Loc).Format(timeLayout))
	}
	j.At = t.UTC()
	return nil
}

// parseAt reads "YYYY-MM-DD HH:MM" (or with a T) in the node's zone, or
// RFC 3339.
func (s Scheduling) parseAt(at string) (time.Time, error) {
	for _, layout := range []string{timeLayout, "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, at, s.Loc); err == nil {
			return t, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%w: at %q is not YYYY-MM-DD HH:MM", errInvalid, at)
}

// grant sets a task's grant: registered tools that are not forbidden and
// do not schedule, bare host names for web.fetch, and a known reply
// target (the call's conversation by default). A reminder has none.
func (s Scheduling) grant(ctx context.Context, c tool.Call, j *schedule.Job, g *grantArgs) error {
	if g == nil {
		g = &grantArgs{}
	}
	if j.Kind == schedule.KindReminder {
		if len(g.Tools) > 0 || len(g.Hosts) > 0 || g.ReplyTo != "" || len(g.Commands) > 0 {
			return fmt.Errorf("%w: a reminder has no grant", errInvalid)
		}
		return nil
	}
	tools, err := s.grantTools(g.Tools)
	if err != nil {
		return err
	}
	hosts, err := grantHosts(g.Hosts, slices.Contains(tools, toolWebFetch))
	if err != nil {
		return err
	}
	cmds, err := grantCommands(g.Commands, tools)
	if err != nil {
		return err
	}
	j.Grant = tool.Grant{Tools: tools, Hosts: hosts, ReplyTo: c.Conv, Commands: cmds}
	if g.ReplyTo != "" && g.ReplyTo != c.Conv {
		if j.Transport, j.Grant.ReplyTo, err = s.Convs.resolve(ctx, c, g.ReplyTo); err != nil {
			return fmt.Errorf("schedule.create: reply_to: %w", err)
		}
	}
	return nil
}

// toolWebFetch is the tool whose hosts a grant lists.
const toolWebFetch = "web.fetch"

// neverGranted are tools an unattended run may never use, registered or
// not: memory is written only with the owner at hand (R-POL-7), and the
// persona only by the owner's own introduction, so a page a task reads
// cannot plant an instruction in either. A language is a person's own choice, and no person is there.
// cells.shared answers a group's message, and group.cells and group.tools are the admin's word
// in a chat.
var neverGranted = []string{toolMemoryWrite, toolMemoryForget, toolPersonaPropose, toolLanguageSet, CellsSharedTool, toolGroupCells, toolGroupTools}

// ungrantable reports whether a grant may never name the tool: the
// schedule tools (a task does not schedule or delete jobs), the module tools
// that change the system (a module is imported, built, installed or written
// only with the owner at hand, R-RUN-9; the reads module.status and
// module.read are grantable, owner 2026-11-10) and neverGranted. This is the
// one list of such tools.
func ungrantable(name string) bool {
	return strings.HasPrefix(name, "schedule.") || slices.Contains(moduleChanging, name) || slices.Contains(neverGranted, name)
}

// moduleChanging are the module tools no grant may name.
var moduleChanging = []string{ModuleImportTool, ModuleBuildTool, ModuleInstallTool, ModuleWriteTool}

// grantTools checks the tools of a grant and returns them sorted, once
// each.
func (s Scheduling) grantTools(names []string) ([]string, error) {
	for _, name := range names {
		spec, ok := s.Specs(name)
		switch {
		case ungrantable(name):
			return nil, fmt.Errorf("%w: a task cannot use %s", errInvalid, name)
		case !ok:
			return nil, fmt.Errorf("%w: unknown tool %q", errInvalid, name)
		case spec.Policy == tool.PolicyForbidden:
			return nil, fmt.Errorf("%w: %s is forbidden", errInvalid, name)
		}
	}
	out := slices.Clone(names)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// grantHosts checks the hosts of a grant: bare lower-case names, given
// exactly when web.fetch is granted.
func grantHosts(hosts []string, fetch bool) ([]string, error) {
	switch {
	case fetch && len(hosts) == 0:
		return nil, fmt.Errorf("%w: web.fetch needs the hosts it may reach", errInvalid)
	case !fetch && len(hosts) > 0:
		return nil, fmt.Errorf("%w: hosts are for web.fetch, which is not granted", errInvalid)
	}
	for _, h := range hosts {
		if !hostPattern.MatchString(h) {
			return nil, fmt.Errorf("%w: host %q is not a bare lower-case host name such as bank.gov.ua", errInvalid, h)
		}
	}
	out := slices.Clone(hosts)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// maxGrantCommands caps the commands of one grant, as the schema says.
const maxGrantCommands = 20

// grantCommands checks the commands a task may run: host.exec granted, each
// argv one the node would run, none forbidden; read ones need no listing but
// are kept as given. The folder must be absolute, as host.exec has it.
func grantCommands(cmds []tool.Command, tools []string) ([]tool.Command, error) {
	if len(cmds) == 0 {
		return nil, nil
	}
	if !slices.Contains(tools, HostExecTool) {
		return nil, fmt.Errorf("%w: grant: commands need host.exec in tools", errInvalid)
	}
	if len(cmds) > maxGrantCommands {
		return nil, fmt.Errorf("%w: grant: at most %d commands", errInvalid, maxGrantCommands)
	}
	for _, cmd := range cmds {
		raw, err := json.Marshal(map[string]any{"argv": cmd.Argv, "dir": cmd.Dir})
		if err != nil {
			return nil, err
		}
		if _, err := hostcmd.ParseExec(raw); err != nil {
			return nil, fmt.Errorf("%w: grant: %w", errInvalid, err)
		}
		if hostcmd.Classify(cmd.Argv).Class == hostcmd.Forbidden {
			return nil, fmt.Errorf("%w: grant: %s never runs", errInvalid, hostcmd.Show(cmd.Argv))
		}
	}
	return cmds, nil
}

// ScheduleCreate is the schedule.create tool.
type ScheduleCreate struct{ s Scheduling }

// NewScheduleCreate returns schedule.create.
func NewScheduleCreate(s Scheduling) *ScheduleCreate { return &ScheduleCreate{s: s} }

// Spec describes schedule.create: a side effect, so the owner confirms, except
// a reminder in a clean session, which the policy lets through (ADR-0089).
func (*ScheduleCreate) Spec() tool.Spec {
	return tool.Spec{
		Name: toolCreate,
		Description: "Schedule a reminder (a fixed text sent at its time, no model) or a task (an instruction run as a full " +
			"assistant turn, unattended). A task runs the model on every run: use one only when each run needs reading or " +
			"judgment (summarize, pick, answer in words). A routine that needs none (watch a value, a feed or a service and tell " +
			"the owner when something happens or changes) is a module, which runs without a model: when module.build is offered, " +
			"build one with the module-writing skill instead of a task. Give cron for a repeating job or at for one time, in the node's time zone. " +
			"A task may use only the tools in its grant, and web.fetch only on the grant's hosts; it runs in its own " +
			"conversation, so its earlier runs are its history. A task's final answer is delivered automatically as a message " +
			"to the grant's reply target, so write the text as what to produce, e.g. \"Get … and write a short message " +
			"with …\", not \"send X a message\". Write a task's text in the language the person is using, and say in it " +
			"which language the answer is to be in: a run has only this text to go by. Write a reminder's text as what the owner is to " +
			"read at its time, e.g. \"Order a flashlight.\", and never start it with \"Reminder\" in any language: the node's messages " +
			"already say it is one. A reminder is set at once in a clean session and shown to the owner with a Delete button; a " +
			"recurring one is sent with a Done button that stops it. The owner confirms a task with its grant.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"kind":{"type":"string","enum":["reminder","task"]},` +
			`"cron":{"type":"string","description":"five fields: minute hour day-of-month month day-of-week (0 = Sunday); numbers, ranges a-b, lists a,b, steps */n; no names"},` +
			`"at":{"type":"string","description":"one time, YYYY-MM-DD HH:MM in the node's time zone"},` +
			`"text":{"type":"string","description":"the reminder's text or the task's instruction"},` +
			`"grant":{"type":"object","description":"a task's tools, the hosts web.fetch may reach (bare names such as bank.gov.ua), and the conversation or person the answer goes to (default: this chat)",` +
			`"properties":{"tools":{"type":"array","items":{"type":"string"}},"hosts":{"type":"array","items":{"type":"string"}},"reply_to":{"type":"string"},` +
			`"commands":{"type":"array","maxItems":20,"items":{"type":"object","properties":{"argv":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":64},` +
			`"dir":{"type":"string"}},"required":["argv"],"additionalProperties":false},` +
			`"description":"exact host commands the runs may execute that need a press; host.exec must be in tools"}},` +
			`"additionalProperties":false}},` +
			`"required":["kind","text"],"additionalProperties":false}`),
		Class:     tool.ClassSideEffect,
		Policy:    tool.PolicyConfirm,
		AdminOnly: true,
	}
}

// Question implements tool.Questioner: what the owner approves, in plain
// words (design section 5.3). An invalid call is refused before anyone
// is asked.
func (t *ScheduleCreate) Question(ctx context.Context, c tool.Call) (string, error) {
	j, err := t.s.job(ctx, c)
	if err != nil {
		return "", err
	}
	if j.Kind == schedule.KindReminder {
		return whole("schedule.create", c.Speak.Text(texts.AskCreateReminder, texts.Vars{varSummary: t.s.summary(ctx, c.Speak, j, c.Conv)}))
	}
	return whole("schedule.create", c.Speak.Text(texts.AskCreateTask, texts.Vars{varSummary: t.s.summary(ctx, c.Speak, j, c.Conv)}))
}

// Run creates the job. A rerun of the same call finds it created.
func (t *ScheduleCreate) Run(ctx context.Context, c tool.Call) (tool.Result, error) {
	j, err := t.s.job(ctx, c)
	if err != nil {
		return tool.Result{}, err
	}
	if err := t.s.Jobs.Create(ctx, j); err != nil && !errors.Is(err, schedule.ErrExists) {
		return tool.Result{}, fmt.Errorf("schedule.create: %w", err)
	}
	res := tool.Result{Text: fmt.Sprintf("created %s %s; %s", j.Kind, j.ID, t.s.timing(texts.Speaker{}, j))}
	if j.Kind != schedule.KindReminder {
		return res, nil
	}
	buttons, err := t.s.buttons(ctx, c.Speak, j, c.Principal, c.Conv, ActionDelete)
	if err != nil {
		return tool.Result{}, fmt.Errorf("schedule.create: %w", err)
	}
	res.Text += ". The owner sees it as a message with a Delete button; confirm in a few words without repeating it."
	res.Out = []event.Outgoing{{IdemKey: c.Key() + ":created", Transport: c.Transport, Conv: c.Conv,
		Text: c.Speak.Text(texts.SchedReminderSet, texts.Vars{varTiming: t.s.timing(c.Speak, j), varText: j.Text}), Buttons: buttons}}
	return res, nil
}

// listArgs are the arguments of schedule.list.
type listArgs struct {
	Show bool `json:"show"`
}

// ScheduleList is the schedule.list tool.
type ScheduleList struct{ s Scheduling }

// NewScheduleList returns schedule.list.
func NewScheduleList(s Scheduling) *ScheduleList { return &ScheduleList{s: s} }

// Spec describes schedule.list: a read. It sends the owner the jobs' cards
// only when asked to show them (ADR-0091).
func (*ScheduleList) Spec() tool.Spec {
	return tool.Spec{
		Name: toolList,
		Description: "List the owner's reminders and scheduled tasks, with their ids. Set show to true only when the owner asked " +
			"to see the list: each job then also goes to the owner as its own message with buttons (Details, Delete, Run now), so " +
			"do not repeat the list, a short remark is enough. Without show nothing is sent to the owner; use it to look a job up. " +
			"A reply to a reminder already names its job, so do not list the jobs to find it.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"show":{"type":"boolean",` +
			`"description":"true only when the owner asked to see the list: every job goes to the chat as its own message with buttons"}},` +
			`"additionalProperties":false}`),
		Class:     tool.ClassRead,
		Policy:    tool.PolicyAuto,
		AdminOnly: true,
		LocalSafe: true,
	}
}

// Run lists the caller's jobs: a line each for the model and, with show, a
// message each, with its buttons, for the owner.
func (t *ScheduleList) Run(ctx context.Context, c tool.Call) (tool.Result, error) {
	var a listArgs
	if err := strictJSON(orEmpty(c.Args), &a); err != nil {
		return tool.Result{}, fmt.Errorf("schedule.list: arguments: %w", err)
	}
	jobs, err := t.s.Jobs.List(ctx, c.Principal)
	if err != nil {
		return tool.Result{}, fmt.Errorf("schedule.list: %w", err)
	}
	if len(jobs) == 0 {
		return tool.Result{Text: "no scheduled jobs"}, nil
	}
	lines := make([]string, 0, len(jobs))
	for _, j := range jobs {
		lines = append(lines, "- "+j.ID+" ("+t.s.title(texts.Speaker{}, j)+", "+t.s.timing(texts.Speaker{}, j)+"): "+j.Text)
	}
	list := strings.Join(lines, "\n")
	if !a.Show {
		return tool.Result{Text: strconv.Itoa(len(jobs)) + " jobs, not shown to the owner:\n" + list}, nil
	}
	out := make([]event.Outgoing, 0, len(jobs))
	for _, j := range jobs {
		buttons, err := t.s.buttons(ctx, c.Speak, j, c.Principal, c.Conv, ActionDetails, ActionDelete, ActionRunNow)
		if err != nil {
			return tool.Result{}, fmt.Errorf("schedule.list: %w", err)
		}
		out = append(out, event.Outgoing{IdemKey: c.Key() + ":list:" + j.ID, Transport: c.Transport, Conv: c.Conv,
			Text: t.s.entry(c.Speak, j), Buttons: buttons})
	}
	return tool.Result{Text: strconv.Itoa(len(jobs)) + " jobs, shown to the owner with buttons:\n" + list, Out: out}, nil
}

// orEmpty is args, or an empty object when the model sent none.
func orEmpty(args json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(args)) == 0 {
		return json.RawMessage(`{}`)
	}
	return args
}

// ScheduleDelete is the schedule.delete tool.
type ScheduleDelete struct{ s Scheduling }

// NewScheduleDelete returns schedule.delete.
func NewScheduleDelete(s Scheduling) *ScheduleDelete { return &ScheduleDelete{s: s} }

// Spec describes schedule.delete: a side effect, which runs at once in a clean
// session and asks in a tainted one (ADR-0091).
func (*ScheduleDelete) Spec() tool.Spec {
	return tool.Spec{
		Name: ActionDelete,
		Description: "Delete one of the owner's reminders or scheduled tasks by its id: the job a reply to a reminder names, " +
			"or one from schedule.list. Use it when the owner says a reminder is done or no longer needed, or asks to stop a job. " +
			"It runs at once unless outside content entered the session, where the owner confirms. System and module jobs " +
			"cannot be deleted. Answer with the one line the result gives and nothing else.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`),
		Class:       tool.ClassSideEffect,
		Policy:      tool.PolicyConfirm,
		AdminOnly:   true,
	}
}

// Question implements tool.Questioner.
func (t *ScheduleDelete) Question(ctx context.Context, c tool.Call) (string, error) {
	j, err := t.s.own(ctx, c)
	if err != nil {
		return "", err
	}
	key := texts.AskDeleteTask
	if j.Kind == schedule.KindReminder {
		key = texts.AskDeleteReminder
	}
	return whole("schedule.delete", c.Speak.Text(key, texts.Vars{varSummary: t.s.summary(ctx, c.Speak, j, c.Conv)}))
}

// deletedLine is what the model reads once a job is deleted: the line it
// answers the owner with, so the chat gets one short message (ADR-0091).
const deletedLine = "deleted %s %s. Answer the owner with exactly this line and nothing else: %s"

// Run deletes the job; schedule.ErrSystem for a system or module job,
// schedule.ErrNotFound for someone else's. Deleting a deleted job of the
// caller's again (a rerun of the turn) gives the same answer.
func (t *ScheduleDelete) Run(ctx context.Context, c tool.Call) (tool.Result, error) {
	var a idArgs
	if err := strictJSON(c.Args, &a); err != nil {
		return tool.Result{}, fmt.Errorf("%s: arguments: %w", ActionDelete, err)
	}
	if err := t.s.Jobs.Delete(ctx, a.ID, c.Principal, c.Key()); err != nil {
		return tool.Result{}, fmt.Errorf("%s: %w", ActionDelete, err)
	}
	j, err := t.s.Jobs.Get(ctx, a.ID)
	if err != nil {
		return tool.Result{}, fmt.Errorf("%s: %w", ActionDelete, err)
	}
	off := c.Speak.Text(texts.SchedOff, texts.Vars{varText: head(shownText(c.Speak, j))})
	return tool.Result{Text: fmt.Sprintf(deletedLine, j.Kind, j.ID, off)}, nil
}

// ScheduleRunNow is the schedule.run_now tool.
type ScheduleRunNow struct{ s Scheduling }

// NewScheduleRunNow returns schedule.run_now.
func NewScheduleRunNow(s Scheduling) *ScheduleRunNow { return &ScheduleRunNow{s: s} }

// Spec describes schedule.run_now: a side effect, so the owner confirms
// when the model asks; the owner's own button asks only for a task that
// may act (design section 5.3).
func (*ScheduleRunNow) Spec() tool.Spec {
	return tool.Spec{
		Name:        ActionRunNow,
		Description: "Run one of the owner's scheduled tasks now, outside its schedule, by its id. The owner confirms; the task's answer goes where its runs go.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`),
		Class:       tool.ClassSideEffect,
		Policy:      tool.PolicyConfirm,
		AdminOnly:   true,
	}
}

// Question implements tool.Questioner.
func (t *ScheduleRunNow) Question(ctx context.Context, c tool.Call) (string, error) {
	j, err := t.s.own(ctx, c)
	if err != nil {
		return "", err
	}
	return whole("schedule.run_now", c.Speak.Text(texts.AskRunNow, texts.Vars{varSummary: t.s.summary(ctx, c.Speak, j, c.Conv)}))
}

// Run puts the task's run now, keyed by the call's key: a confirmed call
// keeps its key, so a rerun of the turn that ran it (a crash before its
// outcome was stored) starts the same run, not a second one (R-DLV-6).
func (t *ScheduleRunNow) Run(ctx context.Context, c tool.Call) (tool.Result, error) {
	var a idArgs
	if err := strictJSON(c.Args, &a); err != nil {
		return tool.Result{}, fmt.Errorf("%s: arguments: %w", ActionRunNow, err)
	}
	if err := t.s.Runner.RunKey(ctx, a.ID, c.Principal, c.Key()); err != nil {
		return tool.Result{}, fmt.Errorf("%s: %w", ActionRunNow, err)
	}
	return tool.Result{Text: "started " + a.ID + "; its answer goes where its runs go"}, nil
}

// own returns the caller's job named in the call's "id"; ErrNotFound for
// someone else's or a deleted one.
func (s Scheduling) own(ctx context.Context, c tool.Call) (schedule.Job, error) {
	var a idArgs
	if err := strictJSON(c.Args, &a); err != nil {
		return schedule.Job{}, fmt.Errorf("%s: arguments: %w", c.Name, err)
	}
	j, err := s.Jobs.Get(ctx, a.ID)
	if err == nil && (j.Deleted || j.Owner != c.Principal) {
		err = fmt.Errorf("%s: job %s: %w", c.Name, a.ID, schedule.ErrNotFound)
	}
	return j, err
}
