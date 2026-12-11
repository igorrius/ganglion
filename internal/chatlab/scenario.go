package chatlab

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// DefaultRepeat is how many times a scenario runs unless it says otherwise.
const DefaultRepeat = 3

// PersonaDefault is the example persona in the repository.
const PersonaDefault = "default"

// ModelScripted runs a scenario on a fake model that plays its script.
const ModelScripted = "scripted"

// Scenario is one check, as data (schemas/chatlab-scenario.schema.json).
type Scenario struct {
	Name    string       `yaml:"name"`
	Why     string       `yaml:"why"`    // the bug it guards against
	Covers  []string     `yaml:"covers"` // files it depends on, relative to the repository; dir/** is a tree
	Repeat  int          `yaml:"repeat"`
	Persona string       `yaml:"persona"` // PersonaDefault or a directory under the scenario's
	Skills  []string     `yaml:"skills"`  // directories copied to workspace/skills
	Model   string       `yaml:"model"`   // "" or ModelScripted
	Script  []ScriptStep `yaml:"script"`
	// Review is the scripted memory review's answers, in order: JSON the
	// review parses (R-MEM-8). After them it answers {"ops":[]}.
	Review []string `yaml:"review"`
	// Vision is the scripted vision model's answers, in order: what it says it
	// sees in a picture. After them it answers "a picture". The answer is
	// "NO IMAGE IN THE REQUEST" when the request carried no image part.
	Vision []string `yaml:"vision"`
	// VisionOff takes the vision model out of the scripted node, so the agent
	// is not offered file.look and cannot look at a picture.
	VisionOff bool `yaml:"vision_off"`
	// VisionFromChat drops the vision model and purpose and marks the
	// scripted chat model as one that reads pictures, so pictures go to the
	// chat model, as on a node whose only model is multimodal (ADR-0123).
	// Its look at a picture is answered from Vision, not the script.
	VisionFromChat bool     `yaml:"vision_from_chat"`
	Pages          []Page   `yaml:"pages"`
	Modules        []Module `yaml:"modules"`
	// Config is the settings the owner wrote for modules, by short name, in the
	// node's ganglion.yaml before it starts.
	Config map[string]map[string]any `yaml:"config"`
	// MCP is a remote MCP server the node can connect, at MCPURL; nil for
	// none.
	MCP *MCPServer `yaml:"mcp"`
	// Edge opens the node's entry for edges, so the steps start_edge and
	// edge_link can run one beside it.
	Edge  bool   `yaml:"edge"`
	Steps []Step `yaml:"steps"`
	Dir   string `yaml:"-"` // where the scenario's file is
}

// ScriptStep is one answer of the scripted model: words or a tool call.
type ScriptStep struct {
	Say    string   `yaml:"say"`
	Tool   string   `yaml:"tool"`
	Args   string   `yaml:"args"`   // JSON
	Writes *Writing `yaml:"writes"` // someone writes while the model works on this answer
	// Hold is how long the model works on this answer before it returns: an
	// Adds step's second message, sent with no pause, then arrives while the
	// first is being answered, whatever the machine's speed.
	Hold time.Duration `yaml:"hold"`
}

// Writing is a message that reaches the inbox before the scripted model's
// answer returns, so that the answer is overtaken by it.
type Writing struct {
	Text      string `yaml:"text"`
	Forwarded bool   `yaml:"forwarded"` // the owner forwards it: outside text
	Other     bool   `yaml:"other"`     // another listed person writes it in the owner's chat
}

// Adds says a message and, after a pause, a second one while the first is
// being answered, and then waits for the node to settle. It serves a real
// model; a scripted one uses Writes, which needs no pause.
type Adds struct {
	Say   string        `yaml:"say"`
	After time.Duration `yaml:"after"`
	Then  string        `yaml:"then"`
}

// Module is a module the node has installed from the start: the lab's probe
// module (runner/runnertest/probe) under Manifest's name, rights and defaults.
// A scenario that builds a module itself lists none.
type Module struct {
	Name     string `yaml:"name"`     // the short name; the manifest's name too
	Manifest string `yaml:"manifest"` // under the scenario's directory
	// Node is the edge the module's line in the node's file names: the node
	// delivers the module there and does not run it. "" runs it on the node.
	Node string `yaml:"node"`
}

// MCPURL is where a scenario's MCP server answers: the lab routes its host
// to a fake on loopback whose certificate the node trusts.
const MCPURL = "https://shop.example.com/mcp"

// MCPServer is a fake remote MCP server (mcpclienttest): its tools, and
// whether it is an OAuth protected resource with a fake authorization
// server of its own.
type MCPServer struct {
	Tools []MCPTool `yaml:"tools"`
	OAuth bool      `yaml:"oauth"`
}

// MCPTool is one tool the server lists.
type MCPTool struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	ReadOnly    bool   `yaml:"read_only"`
}

// Page is a web page the node reaches at URL, served from File.
type Page struct {
	URL  string `yaml:"url"`
	File string `yaml:"file"`
}

// Step is one action; exactly one field is set.
type Step struct {
	Say   string `yaml:"say"`
	Press string `yaml:"press"`
	Judge string `yaml:"judge"` // a claim about the model's last words, for a model to weigh
	// Language checks the model's last words by their letters, with no model:
	// LangRussian or LangUkrainian.
	Language string   `yaml:"language"`
	Send     *File    `yaml:"send"`
	Reply    *Reply   `yaml:"reply"`
	Adds     *Adds    `yaml:"adds"`
	Advance  *Advance `yaml:"advance"`
	Reach    *Reach   `yaml:"reach"`
	Facts    *Facts   `yaml:"facts"`
	// SignIn is the owner signing in from the newest sign-in card: the
	// fake authorization server takes the link, and the owner pastes the
	// line the intake page would show.
	SignIn bool `yaml:"sign_in"`
	// JoinEdge is an edge joining with the code in the newest card that
	// shows one, as the join command on the owner's computer would.
	JoinEdge bool `yaml:"join_edge"`
	// StartEdge runs the edge that joined beside the node, in the same
	// process, as a leaf of the node's embedded server.
	StartEdge bool `yaml:"start_edge"`
	// EdgeLink cuts the edge's link (EdgeDown) or restores it (EdgeUp). A
	// restore waits until the edge is linked again.
	EdgeLink string `yaml:"edge_link"`
	// EdgeEmit makes that many events on the edge, as one of its modules
	// would.
	EdgeEmit int `yaml:"edge_emit"`
	// InstallModule installs a new build of a module the scenario lists, as
	// the owner's install would, and waits for the node to take it.
	InstallModule *Module `yaml:"install_module"`
}

// The two values of Step.EdgeLink.
const (
	EdgeDown = "down"
	EdgeUp   = "up"
)

// Reply is the person replying to the newest bot message whose text holds
// To, with the words Say.
type Reply struct {
	To  string `yaml:"to"`
	Say string `yaml:"say"`
}

// Advance moves one of the node's clocks forward.
type Advance struct {
	Confirmations time.Duration `yaml:"confirmations"`
	Scheduler     time.Duration `yaml:"scheduler"`
}

// Reach declares a state the scenario needs. A real model can skip a tool;
// without the state, the repeat says nothing and does not count.
type Reach struct {
	Journal JournalFact `yaml:"journal"`
	Nudge   string      `yaml:"nudge"` // said once when the state is missing
}

// JournalFact matches rows of the tool-call journal.
type JournalFact struct {
	Tool           string `yaml:"tool"`
	Decision       string `yaml:"decision"`
	ResultContains string `yaml:"result_contains"`
	ErrContains    string `yaml:"err_contains"` // the call failed with an error holding this
	Count          *int   `yaml:"count"`        // nil: at least one
}

// Text is a check on a piece of text.
type Text struct {
	Contains    string `yaml:"contains"`
	NotContains string `yaml:"not_contains"`
}

// JobFact counts live scheduled jobs of a kind.
type JobFact struct {
	Kind  string `yaml:"kind"`
	Count int    `yaml:"count"`
}

// Facts is a closed list of checks on what the node did.
type Facts struct {
	Journal         []JournalFact `yaml:"journal"`
	NoJournal       []JournalFact `yaml:"no_journal"`
	Questions       *int          `yaml:"questions"`        // messages showing an Approve button now
	MessageReplaced string        `yaml:"message_replaced"` // replaced, no buttons, holds this text
	Question        *Text         `yaml:"question"`         // the messages showing an Approve button now
	Reply           *Text         `yaml:"reply"`            // the model's words since the last action
	History         *Text         `yaml:"history"`          // the chat's stored history
	Memory          *Text         `yaml:"memory"`           // files under memory/, not quarantine
	Files           *int          `yaml:"files"`            // attachments shown so far
	Taken           *int          `yaml:"taken"`            // messages that joined a running turn so far
	Replies         *int          `yaml:"replies"`          // the model's messages since the last action
	Jobs            *JobFact      `yaml:"jobs"`
	Tainted         *bool         `yaml:"tainted"`     // the chat's session holds outside content
	Downloads       *int          `yaml:"downloads"`   // files the node fetched from the Bot API so far
	Looks           *int          `yaml:"looks"`       // calls the node made to the scripted vision model so far
	ModelCalls      *int          `yaml:"model_calls"` // calls the node made to a model since it started
	Absent          []string      `yaml:"absent"`      // paths under the node's folder (workspace/…) that must not exist
	Deleted         *int          `yaml:"deleted"`     // the person's messages the bot deleted so far
	ModelSaw        *Text         `yaml:"model_saw"`   // everything a scripted model was sent so far
	Card            *Text         `yaml:"card"`        // the messages showing buttons now
	Edge            *EdgeFact     `yaml:"edge"`        // the edge beside the node; waited for
}

// EdgeFact checks the edge that runs beside the node. The edge works on its
// own clock, so a facts step with an edge fact waits, within a limit, until
// all of it holds.
type EdgeFact struct {
	Linked   *bool `yaml:"linked"`    // its link to the node is up
	Held     *int  `yaml:"held"`      // events its own stream keeps
	CoreHeld *int  `yaml:"core_held"` // its events the node's stream holds
	// Running is the version of the module the edge runs, "" for none.
	Running *RunningFact `yaml:"running"`
	// Actual is what the edge says it runs, as the node reads it.
	Actual *ActualFact `yaml:"actual"`
}

// RunningFact is the version of a module that runs on the edge.
type RunningFact struct {
	Module  string `yaml:"module"`
	Version string `yaml:"version"`
}

// ActualFact is the edge's own report of a module (the actual key).
type ActualFact struct {
	Module  string `yaml:"module"`
	Result  string `yaml:"result"`  // running, refused or removed
	Version string `yaml:"version"` // "" is not checked
}

var nameRE = regexp.MustCompile(`^[a-z0-9-]+$`)

// LoadScenario reads and checks one scenario.
func LoadScenario(path string) (Scenario, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Scenario{}, fmt.Errorf("chatlab: %w", err)
	}
	var s Scenario
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return Scenario{}, fmt.Errorf("chatlab: %s: %w", path, err)
	}
	s.Dir = filepath.Dir(path)
	if s.Repeat == 0 {
		s.Repeat = DefaultRepeat
	}
	if s.Persona == "" {
		s.Persona = PersonaDefault
	}
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if err := s.check(base); err != nil {
		return Scenario{}, fmt.Errorf("chatlab: %s: %w", path, err)
	}
	if err := s.loadFiles(); err != nil {
		return Scenario{}, fmt.Errorf("chatlab: %s: %w", path, err)
	}
	return s, nil
}

// loadFiles reads the content of the files the steps send: Text, or the file
// Path names.
func (s *Scenario) loadFiles() error {
	for i, st := range s.Steps {
		if st.Send == nil {
			continue
		}
		items := []*File{st.Send}
		for j := range st.Send.Album {
			items = append(items, &st.Send.Album[j])
		}
		for _, f := range items {
			switch {
			case f.Path != "":
				b, err := os.ReadFile(filepath.Join(s.Dir, f.Path))
				if err != nil {
					return fmt.Errorf("step %d: %w", i+1, err)
				}
				f.Data = b
			case f.Text != "":
				f.Data = []byte(f.Text)
			}
		}
	}
	return nil
}

// LoadScenarios reads the scenarios of dir: those named, in that order, or
// all of them by name.
func LoadScenarios(dir string, names []string) ([]Scenario, error) {
	if len(names) == 0 {
		files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
		if err != nil {
			return nil, fmt.Errorf("chatlab: %w", err)
		}
		slices.Sort(files)
		for _, f := range files {
			names = append(names, strings.TrimSuffix(filepath.Base(f), ".yaml"))
		}
	}
	out := make([]Scenario, 0, len(names))
	for _, n := range names {
		if !nameRE.MatchString(n) {
			return nil, fmt.Errorf("chatlab: scenario name %q", n)
		}
		s, err := LoadScenario(filepath.Join(dir, n+".yaml"))
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (s Scenario) check(base string) error {
	switch {
	case !nameRE.MatchString(s.Name):
		return fmt.Errorf("name %q must match %s", s.Name, nameRE)
	case s.Name != base:
		return fmt.Errorf("name %q differs from the file %q", s.Name, base)
	case strings.TrimSpace(s.Why) == "":
		return errors.New("why must name the bug this scenario guards against")
	case s.Repeat < 1:
		return fmt.Errorf("repeat %d", s.Repeat)
	}
	return errors.Join(s.checkModel(), s.checkPaths(), s.checkSteps(), s.checkMCP())
}

// checkMCP needs a server with tools for an MCP scenario, OAuth for a
// sign-in, and a scripted model for model_saw.
func (s Scenario) checkMCP() error {
	if s.MCP != nil {
		if len(s.MCP.Tools) == 0 {
			return errors.New("mcp needs tools")
		}
		for _, t := range s.MCP.Tools {
			if t.Name == "" {
				return errors.New("an mcp tool needs a name")
			}
		}
	}
	for i, st := range s.Steps {
		if st.SignIn && (s.MCP == nil || !s.MCP.OAuth) {
			return fmt.Errorf("step %d: sign_in needs mcp with oauth", i+1)
		}
		if st.Facts != nil && (st.Facts.ModelSaw != nil || st.Facts.Looks != nil) && s.Model != ModelScripted {
			return fmt.Errorf("step %d: model_saw and looks read a scripted model", i+1)
		}
	}
	return nil
}

func (s Scenario) checkModel() error {
	switch s.Model {
	case "":
		if len(s.Script) > 0 || len(s.Review) > 0 || len(s.Vision) > 0 || s.VisionOff || s.VisionFromChat {
			return errors.New("script, review, vision, vision_off and vision_from_chat need model: scripted")
		}
	case ModelScripted:
		if len(s.Script) == 0 {
			return errors.New("model: scripted needs a script")
		}
		if err := s.checkVision(); err != nil {
			return err
		}
		for i, st := range s.Script {
			if (st.Say == "") == (st.Tool == "") {
				return fmt.Errorf("script step %d must have say or tool", i+1)
			}
			if st.Writes != nil && st.Writes.Text == "" {
				return fmt.Errorf("script step %d writes nothing", i+1)
			}
		}
	default:
		return fmt.Errorf("model %q", s.Model)
	}
	return nil
}

// checkVision checks the scripted node's vision settings agree.
func (s Scenario) checkVision() error {
	switch {
	case s.VisionOff && s.VisionFromChat:
		return errors.New("vision_off and vision_from_chat exclude each other")
	case s.VisionOff && len(s.Vision) > 0:
		return errors.New("vision answers need the vision model: not vision_off")
	}
	return nil
}

func (s Scenario) checkPaths() error {
	for _, p := range s.Pages {
		if err := checkPageURL(p.URL); err != nil {
			return err
		}
		if err := inside(p.File); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(s.Dir, p.File)); err != nil {
			return fmt.Errorf("page %s: %w", p.File, err)
		}
	}
	if err := s.checkModules(); err != nil {
		return err
	}
	dirs := slices.Clone(s.Skills)
	if s.Persona != PersonaDefault {
		dirs = append(dirs, s.Persona)
	}
	for _, d := range dirs {
		if err := inside(d); err != nil {
			return err
		}
	}
	return nil
}

// checkModules checks the modules a scenario installs from the start and
// those its install_module steps install later.
func (s Scenario) checkModules() error {
	mods := slices.Clone(s.Modules)
	for _, st := range s.Steps {
		m := st.InstallModule
		if m == nil {
			continue
		}
		if m.Node != "" {
			return fmt.Errorf("install_module %s: node is the place of a module listed in modules:, not of a new build", m.Name)
		}
		if !slices.ContainsFunc(s.Modules, func(l Module) bool { return l.Name == m.Name }) {
			return fmt.Errorf("install_module %s: the module is not in the list of modules", m.Name)
		}
		mods = append(mods, *m)
	}
	for _, m := range mods {
		if !nameRE.MatchString(m.Name) || m.Manifest == "" {
			return fmt.Errorf("module %q needs a name and a manifest", m.Name)
		}
		if err := inside(m.Manifest); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(s.Dir, m.Manifest)); err != nil {
			return fmt.Errorf("module %s: %w", m.Name, err)
		}
		if m.Node != "" && !nameRE.MatchString(m.Node) {
			return fmt.Errorf("module %s: node %q is not an edge's name", m.Name, m.Node)
		}
	}
	return nil
}

// inside refuses a path that leaves the scenario's directory.
func inside(rel string) error {
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("path %q is outside the scenario's directory", rel)
	}
	return nil
}

// checkPageURL keeps test pages at public-looking names: every address check
// of the fetcher runs on them as in production.
func checkPageURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("page URL: %w", err)
	}
	if u.Scheme != "http" {
		return fmt.Errorf("page URL %q must be http: the fetcher trusts no test certificate", raw)
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return fmt.Errorf("page URL %q is on loopback", raw)
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return fmt.Errorf("page URL %q names a loopback or other address, not a host", raw)
	}
	return nil
}

func (s Scenario) checkSteps() error {
	canFail := false
	for i, st := range s.Steps {
		if err := st.check(); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if st.Judge != "" && s.Model == ModelScripted {
			return fmt.Errorf("step %d: judge has nothing to read on a scripted model", i+1)
		}
		if st.usesEdge() && !s.Edge {
			return fmt.Errorf("step %d: an edge step needs edge: true", i+1)
		}
		canFail = canFail || st.Judge != "" || st.Language != "" || st.Facts != nil
	}
	if !canFail {
		return errors.New("no facts or judge step: this scenario cannot fail")
	}
	return nil
}

// usesEdge reports whether the step acts on, or reads, the edge beside the node.
func (st Step) usesEdge() bool {
	return st.StartEdge || st.EdgeLink != "" || st.EdgeEmit != 0 || (st.Facts != nil && st.Facts.Edge != nil)
}

func (st Step) check() error {
	set := 0
	for _, on := range []bool{st.Say != "", st.Press != "", st.Judge != "", st.Language != "", st.Send != nil, st.Reply != nil, st.Adds != nil, st.Advance != nil, st.Reach != nil,
		st.Facts != nil && !st.Facts.empty(), st.SignIn, st.JoinEdge, st.StartEdge, st.EdgeLink != "", st.EdgeEmit != 0, st.InstallModule != nil} {
		if on {
			set++
		}
	}
	if set != 1 {
		return fmt.Errorf("a step has one action, this one %d", set)
	}
	switch {
	case st.Language != "" && st.Language != LangRussian && st.Language != LangUkrainian:
		return fmt.Errorf("language %q", st.Language)
	case st.Advance != nil && (st.Advance.Confirmations > 0) == (st.Advance.Scheduler > 0):
		return errors.New("advance moves one clock forward")
	case st.Reply != nil && (st.Reply.To == "" || st.Reply.Say == ""):
		return errors.New("reply needs to and say")
	case st.Adds != nil && (st.Adds.Say == "" || st.Adds.Then == ""):
		return errors.New("adds needs say and then")
	case st.Reach != nil && st.Reach.Journal.Tool == "":
		return errors.New("reach needs journal.tool")
	case st.EdgeLink != "" && st.EdgeLink != EdgeDown && st.EdgeLink != EdgeUp:
		return fmt.Errorf("edge_link %q", st.EdgeLink)
	case st.EdgeEmit < 0:
		return errors.New("edge_emit counts events")
	case st.InstallModule != nil && (!nameRE.MatchString(st.InstallModule.Name) || st.InstallModule.Manifest == ""):
		return errors.New("install_module needs a name and a manifest")
	case st.Send != nil:
		return st.Send.check()
	}
	return nil
}

// check refuses a kind the peer cannot send, a content given twice, and a
// content file outside the scenario's directory.
func (f File) check() error {
	switch {
	case len(f.Album) > 0:
		if f.Kind != "" || f.Name != "" || f.Type != "" || f.Size != 0 || f.Text != "" || f.Path != "" {
			return errors.New("an album has only items and a caption")
		}
		for i, it := range f.Album {
			if len(it.Album) > 0 {
				return errors.New("an album does not hold an album")
			}
			if err := it.check(); err != nil {
				return fmt.Errorf("album item %d: %w", i+1, err)
			}
		}
		return nil
	case f.Kind != KindDocument && f.Kind != KindPhoto:
		return fmt.Errorf("file kind %q", f.Kind)
	case f.Text != "" && f.Path != "":
		return errors.New("a file has text or file, not both")
	case f.Path != "":
		return inside(f.Path)
	}
	return nil
}

func (f *Facts) empty() bool {
	return len(f.Journal) == 0 && len(f.NoJournal) == 0 && f.Questions == nil && f.MessageReplaced == "" && f.Question == nil &&
		f.Reply == nil && f.History == nil && f.Memory == nil && f.Files == nil && f.Jobs == nil && f.Taken == nil && f.Replies == nil &&
		f.Tainted == nil && f.Downloads == nil && f.Looks == nil && f.ModelCalls == nil && len(f.Absent) == 0 && f.Deleted == nil && f.ModelSaw == nil && f.Card == nil && f.Edge == nil
}
