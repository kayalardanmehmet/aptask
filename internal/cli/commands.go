package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"aptask/internal/cli/client"
	"aptask/internal/cli/config"
	"aptask/internal/cli/daemon"
	"aptask/internal/cli/worktree"
	"aptask/internal/protocol"
)

// RunLogin authenticates this workstation against an aptask-server and persists ~/.config/aptask/config.json.
func RunLogin(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(stdout)
	serverURL := fs.String("server", "", "aptask server base URL (e.g. https://tasks.example.com)")
	token := fs.String("token", "", "worker API token (apt_wrk_...)")
	worktreesDir := fs.String("worktrees-dir", "", "directory for local git worktrees (default ~/.aptask/worktrees)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	reader := bufio.NewReader(stdin)

	existingCfg, _ := config.LoadGlobal()
	if strings.TrimSpace(*serverURL) == "" {
		*serverURL = promptString(reader, stdout, "Server URL", existingCfg.ServerURL)
	}
	*serverURL = strings.TrimRight(strings.TrimSpace(*serverURL), "/")
	if *serverURL == "" {
		return errors.New("server URL is required")
	}
	if !strings.HasPrefix(*serverURL, "http://") && !strings.HasPrefix(*serverURL, "https://") {
		*serverURL = "https://" + *serverURL
	}

	if strings.TrimSpace(*token) == "" {
		*token = promptString(reader, stdout, "Worker token (apt_wrk_...)", "")
	}
	*token = strings.TrimSpace(*token)
	if *token == "" {
		return errors.New("worker token is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	api := client.New(*serverURL, *token)
	whoami, err := api.WhoAmI(ctx)
	if err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}

	cfg := existingCfg
	cfg.ServerURL = *serverURL
	cfg.WorkerToken = *token
	cfg.WorkerID = whoami.Worker.ID
	cfg.WorkerName = whoami.Worker.Name
	if strings.TrimSpace(*worktreesDir) != "" {
		expanded, err := config.ExpandHome(*worktreesDir)
		if err != nil {
			return err
		}
		cfg.WorktreesDir = expanded
	} else if cfg.WorktreesDir == "" {
		if wt, err := config.DefaultWorktreesDir(); err == nil {
			cfg.WorktreesDir = wt
		}
	}

	if err := config.SaveGlobal(cfg); err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	cfgPath, _ := config.GlobalConfigPath()
	fmt.Fprintf(stdout, "Logged in as worker %q (%s) on %s (server v%s)\n",
		whoami.Worker.Name, whoami.Worker.ID, *serverURL, whoami.Version)
	fmt.Fprintf(stdout, "Config saved to %s (mode 0600)\n", cfgPath)
	fmt.Fprintf(stdout, "Available projects: %d\n", len(whoami.Projects))
	return nil
}

// RunInit binds the current local git repository to a server Component and creates .aptask.json.
func RunInit(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stdout)
	componentIDFlag := fs.String("component", "", "component ID to bind")
	runnerFlag := fs.String("runner", "", "AI CLI runner (agy or claude)")
	modelFlag := fs.String("model", "", "optional model override")
	baseBranchFlag := fs.String("base-branch", "", "base git branch (default detected from repo)")
	copyFilesFlag := fs.String("copy-files", "", "comma-separated files to copy into worktrees (e.g. .env,.env.local)")
	setupCmdFlag := fs.String("setup", "", "command to run after creating a fresh worktree")
	autoPRFlag := fs.Bool("auto-pr", true, "automatically open a GitHub PR on completion")
	timeoutFlag := fs.Int("timeout", config.DefaultTimeoutMinutes, "execution timeout in minutes")
	nonInteractive := fs.Bool("non-interactive", false, "do not prompt; use flags and smart defaults")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}

	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	repoRoot, err := worktree.DetectRepoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	originURL := worktree.DetectOriginURL(ctx, repoRoot)
	detectedBranch := worktree.DetectDefaultBranch(ctx, repoRoot)

	api := client.New(cfg.ServerURL, cfg.WorkerToken)
	whoami, err := api.WhoAmI(ctx)
	if err != nil {
		return fmt.Errorf("failed to contact server %s: %w", cfg.ServerURL, err)
	}

	type compOption struct {
		project   protocol.Project
		component protocol.Component
	}
	var options []compOption
	for _, p := range whoami.Projects {
		for _, c := range p.Components {
			options = append(options, compOption{project: p, component: c})
		}
	}
	if len(options) == 0 {
		return errors.New("no projects/components found on server — create a project in the web UI first")
	}

	// Pick component (flag -> URL match -> interactive prompt).
	reader := bufio.NewReader(stdin)
	selectedIdx := -1
	if strings.TrimSpace(*componentIDFlag) != "" {
		for i, opt := range options {
			if opt.component.ID == strings.TrimSpace(*componentIDFlag) {
				selectedIdx = i
				break
			}
		}
		if selectedIdx < 0 {
			return fmt.Errorf("component %q not found on server", *componentIDFlag)
		}
	} else {
		defaultIdx := 0
		if originURL != "" {
			normOrigin := normalizeRepoURL(originURL)
			for i, opt := range options {
				if opt.component.RepoURL != "" && normalizeRepoURL(opt.component.RepoURL) == normOrigin {
					defaultIdx = i
					break
				}
			}
		}
		if *nonInteractive {
			selectedIdx = defaultIdx
		} else {
			fmt.Fprintf(stdout, "\nRepository: %s\n", repoRoot)
			if originURL != "" {
				fmt.Fprintf(stdout, "Origin URL: %s\n", originURL)
			}
			fmt.Fprintln(stdout, "\nSelect a Project / Component:")
			for i, opt := range options {
				marker := " "
				if i == defaultIdx {
					marker = "*"
				}
				fmt.Fprintf(stdout, "  %s [%d] %s / %s (%s)\n", marker, i+1, opt.project.Name, opt.component.Name, opt.component.ID)
			}
			raw := promptString(reader, stdout, "Component number", strconv.Itoa(defaultIdx+1))
			num, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || num < 1 || num > len(options) {
				return fmt.Errorf("invalid selection: %q", raw)
			}
			selectedIdx = num - 1
		}
	}
	chosen := options[selectedIdx]

	// Determine runner (agy or claude).
	defaultRunner := detectPreferredRunner()
	runnerStr := strings.TrimSpace(*runnerFlag)
	if runnerStr == "" {
		if *nonInteractive {
			runnerStr = string(defaultRunner)
		} else {
			runnerStr = promptString(reader, stdout, "AI CLI runner (agy/claude)", string(defaultRunner))
		}
	}
	runnerType := protocol.RunnerType(strings.ToLower(strings.TrimSpace(runnerStr)))
	if !runnerType.IsValid() {
		return fmt.Errorf("invalid runner %q (expected 'agy' or 'claude')", runnerStr)
	}

	// Base branch.
	defaultBranch := detectedBranch
	if chosen.component.DefaultBranch != "" {
		defaultBranch = chosen.component.DefaultBranch
	}
	baseBranch := strings.TrimSpace(*baseBranchFlag)
	if baseBranch == "" {
		if *nonInteractive {
			baseBranch = defaultBranch
		} else {
			baseBranch = promptString(reader, stdout, "Base branch", defaultBranch)
		}
	}

	// Copy files (detect existing .env* files as smart defaults).
	var copyFiles []string
	if fs.Lookup("copy-files").Value.String() != "" {
		copyFiles = splitCommaList(*copyFilesFlag)
	} else {
		suggested := detectEnvFiles(repoRoot)
		if *nonInteractive {
			copyFiles = suggested
		} else {
			raw := promptString(reader, stdout, "Files to copy into worktrees (comma-separated)", strings.Join(suggested, ","))
			copyFiles = splitCommaList(raw)
		}
	}

	// Setup command.
	setupCmd := strings.TrimSpace(*setupCmdFlag)
	if setupCmd == "" && !*nonInteractive {
		suggestedSetup := detectSetupCommand(repoRoot)
		setupCmd = promptString(reader, stdout, "Post-worktree setup command (leave blank to skip)", suggestedSetup)
	}

	// Auto-PR & timeout.
	autoPR := *autoPRFlag
	timeoutMin := *timeoutFlag
	model := strings.TrimSpace(*modelFlag)
	if !*nonInteractive {
		autoPRStr := "y"
		if !autoPR {
			autoPRStr = "n"
		}
		ans := strings.ToLower(promptString(reader, stdout, "Auto-create GitHub PR when done? (y/n)", autoPRStr))
		autoPR = ans == "y" || ans == "yes" || ans == "true"

		tRaw := promptString(reader, stdout, "Execution timeout (minutes)", strconv.Itoa(timeoutMin))
		if v, err := strconv.Atoi(strings.TrimSpace(tRaw)); err == nil && v > 0 {
			timeoutMin = v
		}
	}

	repoCfg := protocol.RepoBindingConfig{
		ComponentID:    chosen.component.ID,
		Runner:         runnerType,
		Model:          model,
		BaseBranch:     baseBranch,
		CopyFiles:      copyFiles,
		SetupCommand:   setupCmd,
		AutoPR:         autoPR,
		TimeoutMinutes: timeoutMin,
	}

	if err := config.SaveRepoConfig(repoRoot, repoCfg); err != nil {
		return fmt.Errorf("write %s: %w", config.RepoConfigFileName, err)
	}

	hostname, _ := os.Hostname()
	if _, err := api.UpsertBinding(ctx, client.UpsertBindingRequest{
		ComponentID: chosen.component.ID,
		RunnerType:  runnerType,
		LocalPath:   repoRoot,
		Hostname:    hostname,
	}); err != nil {
		return fmt.Errorf("register binding on server: %w", err)
	}

	cfg.UpsertRepoBinding(config.LocalRepoBinding{
		ComponentID:   chosen.component.ID,
		ProjectID:     chosen.project.ID,
		ProjectName:   chosen.project.Name,
		ComponentName: chosen.component.Name,
		ComponentSlug: chosen.component.Slug,
		LocalPath:     repoRoot,
	})
	if err := config.SaveGlobal(cfg); err != nil {
		return fmt.Errorf("update global config: %w", err)
	}

	fmt.Fprintf(stdout, "\nBound %s -> %s / %s (%s)\n", repoRoot, chosen.project.Name, chosen.component.Name, chosen.component.ID)
	fmt.Fprintf(stdout, "Wrote %s (runner=%s, base_branch=%s, auto_pr=%v, timeout=%dm)\n",
		filepath.Join(repoRoot, config.RepoConfigFileName), runnerType, baseBranch, autoPR, timeoutMin)
	return nil
}

// RunStatus prints worker identity, server connectivity, local repo bindings, and active worktrees.
func RunStatus(args []string, stdout io.Writer) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	fmt.Fprintf(stdout, "Server:        %s\n", cfg.ServerURL)
	fmt.Fprintf(stdout, "Worker:        %s (%s)\n", cfg.WorkerName, cfg.WorkerID)
	fmt.Fprintf(stdout, "Worktrees dir: %s\n", cfg.WorktreesDir)

	api := client.New(cfg.ServerURL, cfg.WorkerToken)
	if whoami, err := api.WhoAmI(ctx); err != nil {
		fmt.Fprintf(stdout, "Connection:    ERROR (%v)\n", err)
	} else {
		fmt.Fprintf(stdout, "Connection:    OK (status=%s, max_concurrency=%d, server=v%s)\n",
			whoami.Worker.Status, whoami.Worker.MaxConcurrency, whoami.Version)
	}

	fmt.Fprintf(stdout, "\nLocal Repository Bindings (%d):\n", len(cfg.Repos))
	if len(cfg.Repos) == 0 {
		fmt.Fprintln(stdout, "  (none — run 'aptask init' inside a git repository)")
	}
	for _, r := range cfg.Repos {
		state := "ok"
		runner := "-"
		if rc, err := config.LoadRepoConfig(r.LocalPath); err != nil {
			state = "missing .aptask.json"
		} else {
			runner = string(rc.Runner)
		}
		fmt.Fprintf(stdout, "  - %s / %s [%s] runner=%s path=%s (%s)\n",
			r.ProjectName, r.ComponentName, r.ComponentID, runner, r.LocalPath, state)
	}

	wtMgr := worktree.NewManager(cfg.WorktreesDir)
	wts, err := wtMgr.ListWorktrees(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "\nActive Local Worktrees (%d):\n", len(wts))
	if len(wts) == 0 {
		fmt.Fprintln(stdout, "  (none)")
	}
	for _, wt := range wts {
		fmt.Fprintf(stdout, "  - [%s] task=%s branch=%s path=%s\n", wt.ComponentSlug, wt.TaskID, wt.Branch, wt.Path)
	}
	return nil
}

// RunCleanup prunes local worktrees belonging to Done/Cancelled tasks (or --all).
func RunCleanup(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	fs.SetOutput(stdout)
	dryRun := fs.Bool("dry-run", false, "list worktrees that would be removed without deleting")
	all := fs.Bool("all", false, "remove all local aptask worktrees regardless of server status")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	wtMgr := worktree.NewManager(cfg.WorktreesDir)

	if *all {
		wts, err := wtMgr.ListWorktrees(ctx)
		if err != nil {
			return err
		}
		if len(wts) == 0 {
			fmt.Fprintln(stdout, "No local worktrees found.")
			return nil
		}
		for _, wt := range wts {
			if *dryRun {
				fmt.Fprintf(stdout, "[dry-run] would remove %s (branch %s)\n", wt.Path, wt.Branch)
				continue
			}
			repoPath := ""
			for _, r := range cfg.Repos {
				if r.ComponentSlug == wt.ComponentSlug {
					repoPath = r.LocalPath
					break
				}
			}
			if err := wtMgr.RemoveWorktreePath(ctx, repoPath, wt.Path, wt.Branch); err != nil {
				fmt.Fprintf(stdout, "failed to remove %s: %v\n", wt.Path, err)
			} else {
				fmt.Fprintf(stdout, "removed %s\n", wt.Path)
			}
		}
		return nil
	}

	api := client.New(cfg.ServerURL, cfg.WorkerToken)
	items, err := api.ListCleanupTasks(ctx)
	if err != nil {
		return fmt.Errorf("fetch cleanup tasks: %w", err)
	}

	removed := 0
	for _, item := range items {
		repoPath := ""
		wtPath := ""
		if binding, ok := cfg.FindRepoByComponentID(item.ComponentID); ok {
			repoPath = binding.LocalPath
			wtPath = wtMgr.WorktreePath(binding.ComponentSlug, item.TaskID)
		} else if info, ok := wtMgr.FindWorktreeByTaskID(ctx, item.TaskID); ok {
			wtPath = info.Path
		}
		if wtPath == "" {
			continue
		}
		if _, err := os.Stat(wtPath); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if *dryRun {
			fmt.Fprintf(stdout, "[dry-run] would remove %s (task %s, status=%s)\n", wtPath, item.TaskID, item.Status)
			removed++
			continue
		}
		if err := wtMgr.RemoveWorktreePath(ctx, repoPath, wtPath, item.BranchName); err != nil {
			fmt.Fprintf(stdout, "failed to remove %s: %v\n", wtPath, err)
		} else {
			fmt.Fprintf(stdout, "removed %s (task %s, status=%s)\n", wtPath, item.TaskID, item.Status)
			removed++
		}
	}

	if removed == 0 {
		fmt.Fprintln(stdout, "No completed/cancelled local worktrees to clean up.")
	}
	return nil
}

// RunDaemon starts the foreground worker daemon until interrupted by SIGINT/SIGTERM.
func RunDaemon(args []string, stdout io.Writer) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if len(cfg.Repos) == 0 {
		fmt.Fprintln(stdout, "Warning: no local repositories bound yet. Run 'aptask init' inside a git repo to accept tasks.")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	api := client.New(cfg.ServerURL, cfg.WorkerToken)
	d := daemon.New(daemon.Options{
		Config:    cfg,
		Client:    api,
		Worktrees: worktree.NewManager(cfg.WorktreesDir),
	})
	return d.Run(ctx)
}

func promptString(r *bufio.Reader, w io.Writer, label, defaultVal string) string {
	if defaultVal != "" {
		fmt.Fprintf(w, "%s [%s]: ", label, defaultVal)
	} else {
		fmt.Fprintf(w, "%s: ", label)
	}
	line, _ := r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return defaultVal
	}
	return line
}

func detectPreferredRunner() protocol.RunnerType {
	if _, err := exec.LookPath("agy"); err == nil {
		return protocol.RunnerAntigravity
	}
	if _, err := exec.LookPath("claude"); err == nil {
		return protocol.RunnerClaude
	}
	return protocol.RunnerAntigravity
}

func detectEnvFiles(repoRoot string) []string {
	candidates := []string{".env", ".env.local", ".env.development.local"}
	var found []string
	for _, name := range candidates {
		if info, err := os.Stat(filepath.Join(repoRoot, name)); err == nil && !info.IsDir() {
			found = append(found, name)
		}
	}
	return found
}

func detectSetupCommand(repoRoot string) string {
	checks := []struct {
		file string
		cmd  string
	}{
		{"pnpm-lock.yaml", "pnpm install"},
		{"yarn.lock", "yarn install"},
		{"package-lock.json", "npm ci"},
		{"package.json", "npm install"},
		{"pubspec.yaml", "flutter pub get"},
		{"go.mod", "go mod download"},
	}
	for _, c := range checks {
		if _, err := os.Stat(filepath.Join(repoRoot, c.file)); err == nil {
			return c.cmd
		}
	}
	return ""
}

func splitCommaList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func normalizeRepoURL(u string) string {
	u = strings.TrimSpace(strings.ToLower(u))
	u = strings.TrimSuffix(u, ".git")
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	u = strings.TrimPrefix(u, "ssh://")
	u = strings.TrimPrefix(u, "git@")
	u = strings.ReplaceAll(u, ":", "/")
	return strings.TrimRight(u, "/")
}
