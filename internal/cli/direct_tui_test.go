package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/daemon"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/gate"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/tui"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func TestRootDirectStartsDaemonlessTUIRunFromUninitializedRepo(t *testing.T) {
	repoDir := setupTestRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "feature/direct-tui")

	rawRoot, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		rawRoot = repoDir
	}
	chdir(t, rawRoot)

	nmHome := os.Getenv("NM_HOME")
	p := paths.WithRoot(nmHome)
	if err := p.EnsureDirs(); err != nil {
		t.Fatalf("ensure dirs: %v", err)
	}

	prevRunTUIWithController := runTUIWithController
	var tuiInvoked bool
	var capturedRun *ipc.RunInfo
	var capturedController tui.Controller
	runTUIWithController = func(ctx context.Context, gotPaths *paths.Paths, controller tui.Controller, run *ipc.RunInfo, latestVersion string) error {
		if ctx == nil {
			t.Fatal("expected command context")
		}
		if gotPaths == nil || gotPaths.Root() != p.Root() {
			t.Fatalf("TUI paths root = %#v, want %q", gotPaths, p.Root())
		}
		if controller == nil {
			t.Fatal("expected direct TUI controller")
		}
		if run == nil {
			t.Fatal("expected initial direct run")
		}
		tuiInvoked = true
		capturedRun = run
		capturedController = controller
		if err := waitForStepStatuses(p, run.ID, []types.StepName{
			types.StepRebase,
			types.StepReview,
			types.StepTest,
			types.StepDocument,
			types.StepLint,
			types.StepPush,
			types.StepPR,
			types.StepCI,
		}, types.StepStatusSkipped); err != nil {
			return err
		}
		return nil
	}
	defer func() { runTUIWithController = prevRunTUIWithController }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := executeCmdWithContext(ctx,
		"--direct",
		"--intent", "validate direct TUI mode",
		"--skip", "review,test,document,lint",
	)
	if err != nil {
		t.Fatalf("no-mistakes --direct failed: %v\n%s", err, out)
	}
	if !tuiInvoked {
		t.Fatal("expected direct TUI runner to be invoked")
	}
	if capturedController == nil {
		t.Fatal("expected direct TUI controller to be captured")
	}
	if capturedRun == nil {
		t.Fatal("expected initial direct run to be captured")
	}

	database, err := db.Open(p.DB())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	repo, err := database.GetRepoByPath(rawRoot)
	if err != nil {
		t.Fatalf("get auto-registered repo: %v", err)
	}
	if repo == nil {
		t.Fatalf("repo %q was not auto-registered", rawRoot)
	}
	if capturedRun.RepoID != repo.ID {
		t.Fatalf("captured run repo = %q, want auto-registered repo %q", capturedRun.RepoID, repo.ID)
	}
	if capturedRun.Branch != "feature/direct-tui" {
		t.Fatalf("captured run branch = %q, want feature/direct-tui", capturedRun.Branch)
	}

	if alive, err := daemon.IsRunning(p); err != nil || alive {
		t.Fatalf("daemon running = %v, err = %v; direct TUI mode must not start the daemon", alive, err)
	}
	assertPathMissing(t, p.Socket(), "daemon socket")
	assertPathMissing(t, p.PIDFile(), "daemon pid file")

	gitConfig, err := os.ReadFile(filepath.Join(rawRoot, ".git", "config"))
	if err != nil {
		t.Fatalf("read git config: %v", err)
	}
	if containsRemote(string(gitConfig), gate.RemoteName) {
		t.Fatalf("direct TUI run should not create %q git remote", gate.RemoteName)
	}
	assertPathMissing(t, p.RepoDir(repo.ID), "gate bare repo")

}

func assertPathMissing(t *testing.T, path, label string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s %q exists", label, path)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat %s %q: %v", label, path, err)
	}
}

func containsRemote(gitConfig, remoteName string) bool {
	return strings.Contains(gitConfig, `[remote "`+remoteName+`"]`)
}

func waitForStepStatuses(p *paths.Paths, runID string, steps []types.StepName, want types.StepStatus) error {
	database, err := db.Open(p.DB())
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer database.Close()

	deadline := time.Now().Add(5 * time.Second)
	var gotStatus map[types.StepName]types.StepStatus
	for time.Now().Before(deadline) {
		rows, err := database.GetStepsByRun(runID)
		if err != nil {
			return fmt.Errorf("get steps for direct run: %w", err)
		}
		gotStatus = make(map[types.StepName]types.StepStatus, len(rows))
		for _, step := range rows {
			gotStatus[step.StepName] = step.Status
		}
		allMatched := true
		for _, step := range steps {
			if gotStatus[step] != want {
				allMatched = false
				break
			}
		}
		if allMatched {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for steps %v to become %s; got %#v", steps, want, gotStatus)
}
