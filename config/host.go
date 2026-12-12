package config

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/igorrius/ganglion/cells"
	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/host"
	"github.com/igorrius/ganglion/internal/redact"
	bgjobs "github.com/igorrius/ganglion/jobs"
	"github.com/igorrius/ganglion/language"
	"github.com/igorrius/ganglion/pdf"
	"github.com/igorrius/ganglion/plan"
	"github.com/igorrius/ganglion/queue/sqlqueue"
	"github.com/igorrius/ganglion/sandbox"
	"github.com/igorrius/ganglion/texts"
	"github.com/igorrius/ganglion/tool/builtin"
	"github.com/igorrius/ganglion/update"
	"github.com/samber/do/v2"
)

// leftoverAge is how long the node's temporary leftovers stay (R-CMD-8).
const leftoverAge = 24 * time.Hour

// tempPrefixes are the names the node gives its temporary folders.
var tempPrefixes = []string{filesTempPrefix, lendTempPrefix, "ganglion-claude-", "ganglion-mcp-", "ganglion-skill-", "ganglion-sandbox-", "ganglion-build-"}

// Places provides the node's places on disk, the one list host.stats and the
// janitor read. A list with an aged place that would empty a shared folder
// is rejected, and the node does not start.
func Places() do.Provider[[]host.Place] {
	return func(i do.Injector) ([]host.Place, error) {
		b := do.MustInvoke[Bootstrap](i)
		ps := []host.Place{
			{Name: host.PlaceDatabase, Path: filepath.Dir(b.DB), Prefix: filepath.Base(b.DB)},
			{Name: host.PlaceWorkspace, Path: b.Agent.Workspace},
			{Name: host.PlaceModules, Path: b.ModulesDir},
			{Name: host.PlaceLanguages, Path: b.Languages},
		}
		if releases, ok := update.DirFor(b.DB); ok {
			ps = append(ps, host.Place{Name: host.PlaceReleases, Path: releases})
		}
		received, err := fileHolds(b)
		if err != nil {
			return nil, err
		}
		ps = append(ps, received...)
		if b.LogDir != "" {
			ps = append(ps, host.Place{Name: host.PlaceLogs, Path: b.LogDir})
		}
		if b.ClaudeDir != "" {
			ps = append(ps, host.Place{Name: host.PlaceClaude, Path: b.ClaudeDir, MaxAge: leftoverAge})
		}
		for _, p := range tempPrefixes {
			ps = append(ps, host.Place{Name: host.PlaceTemp, Path: os.TempDir(), Prefix: p, MaxAge: leftoverAge})
		}
		builds, err := filepath.Abs(buildsDir(b))
		if err != nil {
			return nil, err
		}
		ps = append(ps, host.Place{Name: host.PlaceBuilds, Path: builds, MaxAge: leftoverAge})
		if root := buildConfig(b).TempRoot; root != "" {
			ps = append(ps, host.Place{Name: host.PlaceTemp, Path: root, Prefix: "ganglion-build-", MaxAge: leftoverAge})
		}
		if err := host.CheckPlaces(ps); err != nil {
			return nil, err
		}
		return ps, nil
	}
}

// fileHolds are the places of received files: their bytes, aged by
// files.keep, and the folder they are lent to commands in, emptied at
// start (ADR-0119, ADR-0121). A node with no database file keeps them in
// temporary folders, swept as leftovers.
func fileHolds(b Bootstrap) ([]host.Place, error) {
	if b.DB == "" || b.DB == memoryDB {
		return nil, nil
	}
	dir, err := filesDir(b)
	if err != nil {
		return nil, err
	}
	lend, err := lendDir(b)
	if err != nil {
		return nil, err
	}
	return []host.Place{{Name: host.PlaceFiles, Path: dir, MaxAge: time.Duration(b.Settings.Files.Keep)}, {Name: host.PlaceLent, Path: lend}}, nil
}

// Janitor provides the cleanup of the node's places.
func Janitor() do.Provider[*host.Janitor] {
	return func(i do.Injector) (*host.Janitor, error) {
		return host.NewJanitor(do.MustInvoke[[]host.Place](i), do.MustInvoke[*slog.Logger](i)), nil
	}
}

// hostPrograms are the programs the node needs from its host, the one list
// host.stats and the image check read (ADR-0124).
var hostPrograms = []host.Program{
	{Name: pdf.TextProgram, For: "reading PDFs", Install: pdf.Package},
	{Name: pdf.RenderProgram, For: "looking at PDF pages", Install: pdf.Package},
}

// lackedPrograms are the programs of ps that look does not find.
func lackedPrograms(look func(string) (string, error), ps []host.Program) []update.Lack {
	var out []update.Lack
	for _, p := range ps {
		if _, err := look(p.Name); err != nil {
			out = append(out, update.Lack{Program: p.Name, For: p.For})
		}
	}
	return out
}

// Stats provides host.stats' reader over the node's places.
func Stats() do.Provider[*host.Stats] {
	return func(i do.Injector) (*host.Stats, error) {
		b := do.MustInvoke[Bootstrap](i)
		return host.NewStats(do.MustInvoke[[]host.Place](i), filepath.Dir(b.DB), host.WithPrograms(exec.LookPath, hostPrograms...)), nil
	}
}

// Runner provides the runner of host commands, in the sandbox.
func Runner() do.Provider[*host.Runner] {
	return func(i do.Injector) (*host.Runner, error) { return newRunner(i, host.DefaultLimits()) }
}

// newRunner builds the runner of host commands with lim and opts.
func newRunner(i do.Injector, lim host.Limits, opts ...host.RunnerOption) (*host.Runner, error) {
	b := do.MustInvoke[Bootstrap](i)
	opts = append([]host.RunnerOption{
		host.WithRedact(secretRedact(b)),
		host.WithRunnerLog(do.MustInvoke[*slog.Logger](i)),
		host.WithJobs(do.MustInvoke[*bgjobs.Registry](i)),
	}, opts...)
	return host.NewRunner(do.MustInvoke[Startup](i), do.MustInvoke[Database](i).DB, do.MustInvoke[*sandbox.Sandbox](i),
		do.MustInvoke[*sqlqueue.Queue](i).Put, lim, opts...)
}

// BackgroundJobs provides the registry of background jobs and their cards
// (R-LIVE-9), in each person's language.
func BackgroundJobs() do.Provider[*bgjobs.Registry] {
	return func(i do.Injector) (*bgjobs.Registry, error) {
		store, err := bgjobs.NewStore(do.MustInvoke[Startup](i), do.MustInvoke[Database](i).DB)
		if err != nil {
			return nil, err
		}
		return bgjobs.New(bgjobs.Deps{Store: store, Outbox: do.MustInvoke[*sqlqueue.Queue](i),
			Lang: do.MustInvoke[*language.Store](i).Resolve, Texts: do.MustInvoke[*texts.Catalog](i),
			Log: do.MustInvoke[*slog.Logger](i)}), nil
	}
}

// Builds provides the queue that runs module builds in the background, one
// at a time, with a card each and a module.built event at the end (R-RUN-9,
// ADR-0069).
func Builds() do.Provider[*builtin.BuildQueue] {
	return func(i do.Injector) (*builtin.BuildQueue, error) {
		b := do.MustInvoke[Bootstrap](i)
		return builtin.NewBuildQueue(builtin.BuildQueueDeps{Dir: buildJobsDir(b), Jobs: do.MustInvoke[*bgjobs.Registry](i),
			Put: do.MustInvoke[*sqlqueue.Queue](i).Put, Now: time.Now, After: time.After, Log: do.MustInvoke[*slog.Logger](i)}), nil
	}
}

// Switch provides the kill switch of host.exec, its cell defined at start.
func Switch() do.Provider[*host.Switch] {
	return func(i do.Injector) (*host.Switch, error) {
		return host.NewSwitch(do.MustInvoke[Startup](i), do.MustInvoke[*cells.Service](i))
	}
}

// sandboxGate is open while the sandbox is on. Skill scripts run behind it
// alone: the kill switch stops host.exec, not skills.
type sandboxGate struct{ s *sandbox.Sandbox }

func (g sandboxGate) Open() bool { ok, _ := g.s.Ready(); return ok }

// commandGate is open while the sandbox is on and the kill switch is not off.
type commandGate struct {
	sandboxGate
	sw *host.Switch
}

func (g commandGate) Open() bool { return g.sandboxGate.Open() && g.sw.Open() }

// secretRedact removes secrets by pattern and the node's own secret values,
// for command output and the alert that names a command.
func secretRedact(b Bootstrap) func(string) string {
	values := redact.Values(b.SecretValues()...)
	return func(s string) string { return values(redact.String(s)) }
}

// commandHome is the node user's home: the folder of a host command without
// dir, for host.exec, the policy, the agent and the plans alike.
func commandHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "/"
	}
	return home
}

// HostExec provides host.exec over the runner, in the node user's home.
func HostExec() do.Provider[*builtin.HostExec] {
	return func(i do.Injector) (*builtin.HostExec, error) {
		s := do.MustInvoke[*sandbox.Sandbox](i)
		return builtin.NewHostExec(do.MustInvoke[*host.Runner](i), host.NewIgnored(s), commandGate{sandboxGate{s}, do.MustInvoke[*host.Switch](i)}, commandHome(),
			builtin.WithPlanTicks(do.MustInvoke[*plan.Store](i), do.MustInvoke[*slog.Logger](i)),
			builtin.WithLending(do.MustInvoke[*files.Lender](i), do.MustInvoke[*files.Store](i), do.MustInvoke[*slog.Logger](i))), nil
	}
}
