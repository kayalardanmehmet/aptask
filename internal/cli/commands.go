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
	"aptask/internal/cli/runner"
	"aptask/internal/cli/service"
	"aptask/internal/cli/update"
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
	initCtx, initCancel := context.WithTimeout(context.Background(), 20*time.Second)
	repoRoot, err := worktree.DetectRepoRoot(initCtx, cwd)
	if err != nil {
		initCancel()
		return err
	}
	originURL := worktree.DetectOriginURL(initCtx, repoRoot)

	api := client.New(cfg.ServerURL, cfg.WorkerToken)
	whoami, err := api.WhoAmI(initCtx)
	initCancel()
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
		CopyFiles:      copyFiles,
		SetupCommand:   setupCmd,
		AutoPR:         autoPR,
		TimeoutMinutes: timeoutMin,
	}

	if err := config.SaveRepoConfig(repoRoot, repoCfg); err != nil {
		return fmt.Errorf("write %s: %w", config.RepoConfigFileName, err)
	}

	hostname, _ := os.Hostname()
	bindCtx, bindCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer bindCancel()
	if _, err := api.UpsertBinding(bindCtx, client.UpsertBindingRequest{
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

	compBranch := strings.TrimSpace(chosen.component.DefaultBranch)
	if compBranch == "" {
		compBranch = config.DefaultBaseBranch
	}
	fmt.Fprintf(stdout, "\nBound %s -> %s / %s (%s)\n", repoRoot, chosen.project.Name, chosen.component.Name, chosen.component.ID)
	fmt.Fprintf(stdout, "Wrote %s (runner=%s, default_branch=%s [from server], auto_pr=%v, timeout=%dm)\n",
		filepath.Join(repoRoot, config.RepoConfigFileName), runnerType, compBranch, autoPR, timeoutMin)

	if pid := notifyRunningServiceReload(); pid > 0 {
		fmt.Fprintf(stdout, "Signaled running aptask daemon (PID %d) to reload repository bindings.\n", pid)
	}
	if folder := config.MacOSTCCProtectedFolder(repoRoot); folder != "" {
		printMacOSTCCWarning(stdout, folder)
	}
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
		if whoami.Settings != nil {
			ws := protocol.NormalizeWorkspaceSettings(*whoami.Settings)
			fmt.Fprintf(stdout, "Default tier:  %s\n", ws.DefaultModelTier)
			for _, rt := range []protocol.RunnerType{protocol.RunnerAntigravity, protocol.RunnerClaude} {
				if m, ok := ws.RunnerTiers[rt]; ok {
					fmt.Fprintf(stdout, "  %-6s tiers: fast=%s(%s), balanced=%s(%s), deep=%s(%s)\n",
						rt,
						m.Fast.Model, m.Fast.Effort,
						m.Balanced.Model, m.Balanced.Effort,
						m.Deep.Model, m.Deep.Effort,
					)
				}
			}
		}
	}

	fmt.Fprintf(stdout, "\nLocal Repository Bindings (%d):\n", len(cfg.Repos))
	if len(cfg.Repos) == 0 {
		fmt.Fprintln(stdout, "  (none — run 'aptask init' inside a git repository)")
	}
	tccFolders := make(map[string]struct{})
	for _, r := range cfg.Repos {
		state := "ok"
		runner := "-"
		if rc, err := config.LoadRepoConfig(r.LocalPath); err != nil {
			state = "missing .aptask.json"
		} else {
			runner = string(rc.Runner)
		}
		if folder := config.MacOSTCCProtectedFolder(r.LocalPath); folder != "" {
			tccFolders[folder] = struct{}{}
		}
		fmt.Fprintf(stdout, "  - %s / %s [%s] runner=%s path=%s (%s)\n",
			r.ProjectName, r.ComponentName, r.ComponentID, runner, r.LocalPath, state)
	}
	if len(tccFolders) > 0 {
		for folder := range tccFolders {
			printMacOSTCCWarning(stdout, folder)
			break
		}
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
		Config:       cfg,
		ConfigLoader: config.LoadGlobal,
		Client:       api,
		Worktrees:    worktree.NewManager(cfg.WorktreesDir),
	})
	stopReload := watchReloadSignal(ctx, func() {
		d.ReloadConfig()
	})
	defer stopReload()
	return d.Run(ctx)
}

// RunAttach opens an interactive agy or claude session inside the task's isolated git worktree.
func RunAttach(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	var runnerFlag string
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: aptask attach <task-id|#seq> [--runner agy|claude]")
			return nil
		case arg == "--runner" && i+1 < len(args):
			runnerFlag = args[i+1]
			i++
		case strings.HasPrefix(arg, "--runner="):
			runnerFlag = strings.TrimPrefix(arg, "--runner=")
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown flag %q (usage: aptask attach <task-id|#seq> [--runner agy|claude])", arg)
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) == 0 {
		return errors.New("task ID is required (usage: aptask attach <task-id|#seq> [--runner agy|claude])")
	}
	taskRef := strings.TrimSpace(positional[0])

	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	wtMgr := worktree.NewManager(cfg.WorktreesDir)
	api := client.New(cfg.ServerURL, cfg.WorkerToken)

	var (
		task       protocol.Task
		comp       protocol.Component
		serverResp bool
	)
	if detail, err := api.GetTask(ctx, taskRef); err == nil {
		task = detail.Task
		comp = detail.Component
		serverResp = true
	} else {
		// Graceful offline fallback if a matching local worktree already exists.
		if info, ok := wtMgr.FindWorktreeByTaskID(ctx, taskRef); ok {
			task.ID = info.TaskID
			task.BranchName = info.Branch
		} else {
			return fmt.Errorf("failed to resolve task %q from server: %w", taskRef, err)
		}
	}

	// Locate existing local worktree or materialize it from the bound repository.
	var wtPath string
	var repoCfg protocol.RepoBindingConfig
	if binding, ok := cfg.FindRepoByComponentID(task.ComponentID); ok {
		if rc, err := config.LoadRepoConfig(binding.LocalPath); err == nil {
			repoCfg = rc
		}
		candidate := wtMgr.WorktreePath(binding.ComponentSlug, task.ID)
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			wtPath = candidate
		} else if serverResp && task.BranchName != "" {
			fmt.Fprintf(stdout, "Worktree not found locally; checking out branch %s...\n", task.BranchName)
			slug := binding.ComponentSlug
			if slug == "" {
				slug = comp.Slug
			}
			baseBranch := strings.TrimSpace(task.BaseBranch)
			if baseBranch == "" {
				baseBranch = strings.TrimSpace(comp.DefaultBranch)
			}
			if baseBranch == "" {
				baseBranch = config.DefaultBaseBranch
			}
			ensured, err := wtMgr.EnsureWorktree(context.Background(), worktree.EnsureOptions{
				RepoPath:       binding.LocalPath,
				ComponentSlug:  slug,
				TaskID:         task.ID,
				TaskSeq:        task.SeqNum,
				TaskTitle:      task.Title,
				ExistingBranch: task.BranchName,
				BaseBranch:     baseBranch,
				CopyFiles:      repoCfg.CopyFiles,
				SetupCommand:   repoCfg.SetupCommand,
			})
			if err != nil {
				return fmt.Errorf("prepare worktree for attach: %w", err)
			}
			wtPath = ensured.WorktreePath
		}
	}
	if wtPath == "" {
		if info, ok := wtMgr.FindWorktreeByTaskID(ctx, task.ID); ok {
			wtPath = info.Path
			if task.BranchName == "" {
				task.BranchName = info.Branch
			}
		}
	}
	if wtPath == "" {
		return fmt.Errorf("no local worktree found for task %s (has a worker claimed it on this machine?)", task.ID)
	}

	localMeta, _ := worktree.LoadSessionMetadata(wtPath)

	sessionID := strings.TrimSpace(task.AISessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(localMeta.AISessionID)
	}

	var runnerType protocol.RunnerType
	switch {
	case strings.TrimSpace(runnerFlag) != "":
		runnerType = protocol.RunnerType(strings.ToLower(strings.TrimSpace(runnerFlag)))
	case strings.TrimSpace(task.RunnerType) != "":
		runnerType = protocol.RunnerType(strings.ToLower(strings.TrimSpace(task.RunnerType)))
	case localMeta.Runner.IsValid():
		runnerType = localMeta.Runner
	case repoCfg.Runner.IsValid():
		runnerType = repoCfg.Runner
	default:
		runnerType = detectPreferredRunner()
	}
	if !runnerType.IsValid() {
		return fmt.Errorf("invalid runner %q (expected 'agy' or 'claude')", runnerType)
	}

	adapter, err := runner.New(runnerType)
	if err != nil {
		return err
	}
	cmd, err := adapter.AttachCommand(wtPath, sessionID, repoCfg.ExtraArgs)
	if err != nil {
		return err
	}
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	fmt.Fprintf(stdout, "Attaching to task %s in %s\n", task.ID, wtPath)
	if task.BranchName != "" {
		fmt.Fprintf(stdout, "  Branch:  %s\n", task.BranchName)
	}
	fmt.Fprintf(stdout, "  Runner:  %s\n", runnerType)
	if sessionID != "" {
		fmt.Fprintf(stdout, "  Session: %s\n\n", sessionID)
	} else {
		fmt.Fprintf(stdout, "  Session: (none recorded yet — starting fresh interactive session)\n\n")
	}

	return cmd.Run()
}

// RunService manages the OS background daemon service (macOS launchd / Linux systemd).
func RunService(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printServiceUsage(stdout)
		return nil
	}

	sub := args[0]
	subArgs := args[1:]

	opts, err := service.ResolveDefaultOptions()
	if err != nil {
		return err
	}
	mgr, err := service.New(opts)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch sub {
	case "install":
		cfg, err := config.LoadGlobal()
		if err != nil {
			return fmt.Errorf("cannot install service before logging in: %w", err)
		}
		if err := mgr.Install(ctx); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Installed and started aptask background service.\n")
		fmt.Fprintf(stdout, "  Service file: %s\n", mgr.ServicePath())
		fmt.Fprintf(stdout, "  Log file:     %s\n", mgr.LogPath())
		for _, r := range cfg.Repos {
			if folder := config.MacOSTCCProtectedFolder(r.LocalPath); folder != "" {
				printMacOSTCCWarning(stdout, folder)
				break
			}
		}
		return nil

	case "uninstall":
		if err := mgr.Uninstall(ctx); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Uninstalled aptask background service (%s).\n", mgr.ServicePath())
		return nil

	case "start":
		if err := mgr.Start(ctx); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Started aptask background service.")
		return nil

	case "stop":
		if err := mgr.Stop(ctx); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Stopped aptask background service.")
		return nil

	case "restart":
		if err := mgr.Restart(ctx); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Restarted aptask background service.")
		return nil

	case "status":
		st, err := mgr.Status(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Platform:     %s\n", st.Platform)
		fmt.Fprintf(stdout, "Installed:    %v\n", st.Installed)
		fmt.Fprintf(stdout, "Running:      %v", st.Running)
		if st.PID > 0 {
			fmt.Fprintf(stdout, " (PID %d)", st.PID)
		}
		fmt.Fprintln(stdout)
		if st.Detail != "" {
			fmt.Fprintf(stdout, "State:        %s\n", st.Detail)
		}
		fmt.Fprintf(stdout, "Service file: %s\n", st.ServicePath)
		fmt.Fprintf(stdout, "Log file:     %s\n", st.LogPath)
		return nil

	case "logs":
		fs := flag.NewFlagSet("service logs", flag.ContinueOnError)
		fs.SetOutput(stderr)
		lines := fs.Int("n", service.DefaultLogLines, "number of trailing log lines to show")
		follow := fs.Bool("f", false, "follow log output continuously")
		followLong := fs.Bool("follow", false, "follow log output continuously")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		return service.ReadLogs(ctx, mgr.LogPath(), *lines, *follow || *followLong, stdout)

	default:
		printServiceUsage(stderr)
		return fmt.Errorf("unknown service subcommand %q", sub)
	}
}

func printServiceUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: aptask service <subcommand> [options]

Subcommands:
  install     Install and start aptask daemon as an OS background service (launchd / systemd)
  uninstall   Stop and remove the background service
  start       Start the installed background service
  stop        Stop the background service
  restart     Restart the background service
  status      Show background service installation and runtime status
  logs        Show daemon logs (-n <lines>, -f/--follow)
`)
}

// RunUpdate checks GitHub Releases and atomically replaces the current aptask CLI binary.
func RunUpdate(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	checkOnly := fs.Bool("check", false, "check if a newer version is available without installing")
	targetVersion := fs.String("version", "", "install a specific version tag (e.g. v0.1.2)")
	repoFlag := fs.String("repo", "", "GitHub repository in owner/name format (overrides APTASK_RELEASE_REPO)")
	force := fs.Bool("force", false, "reinstall even if already on the target version")
	noRestart := fs.Bool("no-restart", false, "do not restart the background OS service after updating")
	if err := fs.Parse(args); err != nil {
		return err
	}

	repo := update.ResolveRepo(*repoFlag, os.Getenv("APTASK_RELEASE_REPO"), protocol.ReleaseRepo)
	if repo == "" {
		return errors.New("release repository is not configured in this build — pass --repo <owner/repo> or set APTASK_RELEASE_REPO")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := update.Run(ctx, update.Options{
		CurrentVersion:   protocol.Version,
		RequestedVersion: *targetVersion,
		Repo:             repo,
		CheckOnly:        *checkOnly,
		Force:            *force,
	})
	if err != nil {
		return err
	}

	if *checkOnly {
		if res.UpdateAvailable {
			fmt.Fprintf(stdout, "Update available: v%s -> v%s (%s)\n", res.CurrentVersion, res.TargetVersion, res.Repo)
			fmt.Fprintln(stdout, "Run 'aptask update' to install.")
		} else {
			fmt.Fprintf(stdout, "aptask is already up to date (v%s).\n", res.CurrentVersion)
		}
		return nil
	}

	if !res.Updated {
		fmt.Fprintf(stdout, "aptask is already up to date (v%s). Use --force to reinstall.\n", res.CurrentVersion)
		return nil
	}

	fmt.Fprintf(stdout, "Updated aptask: v%s -> v%s (%s)\n", res.CurrentVersion, res.TargetVersion, res.ExecPath)

	if !*noRestart {
		if opts, err := service.ResolveDefaultOptions(); err == nil {
			if mgr, err := service.New(opts); err == nil {
				if st, err := mgr.Status(ctx); err == nil && st.Installed && st.Running {
					fmt.Fprintln(stdout, "Restarting background aptask service...")
					if err := mgr.Restart(ctx); err != nil {
						fmt.Fprintf(stderr, "warning: failed to restart background service: %v (run 'aptask service restart' manually)\n", err)
					} else {
						fmt.Fprintln(stdout, "Background aptask service restarted.")
					}
				}
			}
		}
	}
	return nil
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
	// Detect Flutter Version Management (FVM) before falling back to global flutter.
	if _, err := os.Stat(filepath.Join(repoRoot, "pubspec.yaml")); err == nil {
		for _, fvmMarker := range []string{".fvmrc", filepath.Join(".fvm", "fvm_config.json"), ".fvm"} {
			if _, err := os.Stat(filepath.Join(repoRoot, fvmMarker)); err == nil {
				return "fvm flutter pub get"
			}
		}
	}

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

func notifyRunningServiceReload() int {
	// Never signal the host's background OS service when using an explicit config path override (e.g. tests).
	if strings.TrimSpace(os.Getenv(config.EnvConfigPathOverride)) != "" {
		return 0
	}
	opts, err := service.ResolveDefaultOptions()
	if err != nil {
		return 0
	}
	mgr, err := service.New(opts)
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, err := mgr.Status(ctx)
	if err != nil || !st.Running || st.PID <= 0 {
		return 0
	}
	if err := signalProcessReload(st.PID); err != nil {
		return 0
	}
	return st.PID
}

func printMacOSTCCWarning(w io.Writer, folder string) {
	fmt.Fprintf(w, "\nWarning (macOS): this repository is inside ~/%s, which is TCC-protected.\n", folder)
	fmt.Fprintf(w, "  Background launchd daemons accessing ~/%s trigger a macOS Privacy & Security prompt\n", folder)
	fmt.Fprintf(w, "  that can stall tasks when running headless (and may re-prompt after `aptask update`).\n")
	fmt.Fprintf(w, "  Tip: approve Desktop/Documents/Downloads or Full Disk Access for aptask in System Settings,\n")
	fmt.Fprintf(w, "  or keep bound repositories outside ~/%s (e.g. ~/dev or ~/projects).\n", folder)
}
