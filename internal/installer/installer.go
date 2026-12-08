package installer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/cmerk2021/cmam/internal/config"
	"github.com/cmerk2021/cmam/internal/github"
	"github.com/cmerk2021/cmam/internal/hooks"
	"github.com/cmerk2021/cmam/internal/registry"
	"github.com/cmerk2021/cmam/internal/state"
	"github.com/cmerk2021/cmam/internal/ui"
)

// Installer orchestrates the full install pipeline for apps.
type Installer struct {
	Paths    config.Paths
	GH       *github.Client
	Registry *registry.Client
	State    *state.Store
	Reporter ui.Reporter
	// Force allows overwriting binaries CMAM did not install.
	Force bool
	// NoHooks skips all registry-defined lifecycle hooks.
	NoHooks bool
	// HookTimeout overrides hooks.DefaultTimeout when non-zero.
	HookTimeout time.Duration
}

// Result summarizes a completed (or skipped) install.
type Result struct {
	Name    string
	Version string
	Path    string
	// Skipped is true when the requested version was already installed.
	Skipped bool
	// Switched is true when a different version replaced an installed one.
	Switched bool
	// Previous is the previously installed version, if any.
	Previous string
	// HookWarnings lists post-hook failures; the action itself succeeded.
	HookWarnings []string
}

// runHook runs one hook as its own reporter step. It is a no-op when hooks
// are disabled or the command is empty. extra is appended to the standard
// CMAM_* environment.
func (ins *Installer) runHook(ctx context.Context, app string, ev hooks.Event, h hooks.Hooks, env []string) error {
	cmdline := h.Command(ev)
	if cmdline == "" || ins.NoHooks {
		return nil
	}
	step := ev.Label()
	ins.Reporter.StepStart(app, step)
	start := time.Now()
	env = append(env, "CMAM_HOOK="+string(ev), "CMAM_APP="+app,
		"CMAM_BIN_DIR="+ins.Paths.BinDir, "CMAM_BIN_PATH="+filepath.Join(ins.Paths.BinDir, app))
	out, err := hooks.Run(ctx, cmdline, env, ins.HookTimeout)
	if err != nil {
		ins.Reporter.StepFail(app, step, err)
		return err
	}
	ins.Reporter.StepDone(app, step, time.Since(start))
	if out != "" {
		ins.Reporter.Info(out)
	}
	return nil
}

// Install installs the named app at the given normalized version (empty for
// latest), driving the Reporter through each step.
func (ins *Installer) Install(ctx context.Context, name, wantVersion string, refresh bool) (Result, error) {
	// Step 1: resolve app and version.
	step := "Resolve"
	ins.Reporter.AppStart(name, "")
	ins.Reporter.StepStart(name, step)
	start := time.Now()

	manifest, err := ins.Registry.Get(ctx, name, refresh)
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	version := wantVersion
	if version == "" {
		version, err = ins.GH.LatestVersion(ctx, manifest.Repo)
		if err != nil {
			ins.Reporter.StepFail(name, step, err)
			return Result{}, err
		}
	}
	ins.Reporter.AppStart(name, "v"+version)

	installed, err := ins.State.Load()
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	prev, wasInstalled := installed[name]
	if wasInstalled && prev.Version == version {
		if _, statErr := os.Stat(prev.BinaryPath); statErr == nil {
			ins.Reporter.StepDone(name, step, time.Since(start))
			ins.Reporter.Info(fmt.Sprintf("%s v%s is already installed at %s", name, version, prev.BinaryPath))
			return Result{Name: name, Version: version, Path: prev.BinaryPath, Skipped: true}, nil
		}
	}

	destPath := filepath.Join(ins.Paths.BinDir, name)
	if !wasInstalled && !ins.Force {
		if _, statErr := os.Lstat(destPath); statErr == nil {
			err := fmt.Errorf("%s exists but was not installed by cmam; use --force to overwrite", destPath)
			ins.Reporter.StepFail(name, step, err)
			return Result{}, err
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			ins.Reporter.StepFail(name, step, statErr)
			return Result{}, statErr
		}
	}

	goos, goarch, err := github.SupportedPlatform()
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	asset := github.AssetName(name, version, goos, goarch)
	tag := github.TagFor(version)
	ins.Reporter.StepDone(name, step, time.Since(start))

	// Step 2: download archive and checksums.
	step = "Download"
	ins.Reporter.StepStart(name, step)
	start = time.Now()
	archivePath := filepath.Join(ins.Paths.DownloadDir, asset)
	sumsPath := filepath.Join(ins.Paths.DownloadDir, fmt.Sprintf("%s_%s_checksums.txt", name, version))
	err = ins.GH.Download(ctx, github.DownloadURL(manifest.Repo, tag, asset), archivePath,
		func(done, total int64) { ins.Reporter.StepProgress(name, step, done, total) })
	if err == nil {
		err = ins.GH.Download(ctx, github.DownloadURL(manifest.Repo, tag, "checksums.txt"), sumsPath, nil)
	}
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	ins.Reporter.StepDone(name, step, time.Since(start))

	// Step 3: verify SHA-256 against checksums.txt.
	step = "Verify"
	ins.Reporter.StepStart(name, step)
	start = time.Now()
	sumsFile, err := os.Open(sumsPath)
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	sums, err := ParseChecksums(sumsFile)
	sumsFile.Close()
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	sha, err := VerifyChecksum(archivePath, asset, sums)
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	ins.Reporter.StepDone(name, step, time.Since(start))

	// Step 4: extract the binary.
	step = "Extract"
	ins.Reporter.StepStart(name, step)
	start = time.Now()
	extracted, err := ExtractBinary(archivePath, name, ins.Paths.DownloadDir)
	if err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	defer os.Remove(extracted)
	ins.Reporter.StepDone(name, step, time.Since(start))

	// Pre-hook: runs only once everything is verified and the binary is
	// about to be swapped in, so a failure here changes nothing.
	preEv, postEv, action := hooks.PreInstall, hooks.PostInstall, "install"
	hookEnv := []string{"CMAM_VERSION=" + version}
	if wasInstalled && prev.Version != version {
		preEv, postEv, action = hooks.PreUpdate, hooks.PostUpdate, "update"
		hookEnv = append(hookEnv, "CMAM_PREVIOUS_VERSION="+prev.Version)
	}
	hookEnv = append(hookEnv, "CMAM_ACTION="+action)
	if err := ins.runHook(ctx, name, preEv, manifest.Hooks, hookEnv); err != nil {
		return Result{}, fmt.Errorf("%s aborted by %s: %w", action, preEv, err)
	}

	// Step 5: atomically install.
	step = "Install"
	ins.Reporter.StepStart(name, step)
	start = time.Now()
	if err := ctx.Err(); err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	if err := AtomicInstall(extracted, destPath); err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	ins.Reporter.StepDone(name, step, time.Since(start))

	// Step 6: record state.
	step = "Record"
	ins.Reporter.StepStart(name, step)
	start = time.Now()
	rec := state.Record{
		Name:          name,
		Version:       version,
		Repo:          manifest.Repo,
		InstalledAt:   time.Now().UTC(),
		BinaryPath:    destPath,
		ArchiveSHA256: sha,
		Hooks:         manifest.Hooks,
	}
	if err := ins.State.Set(rec); err != nil {
		ins.Reporter.StepFail(name, step, err)
		return Result{}, err
	}
	ins.Reporter.StepDone(name, step, time.Since(start))

	res := Result{Name: name, Version: version, Path: destPath}
	if wasInstalled {
		res.Switched = prev.Version != version
		res.Previous = prev.Version
	}
	// Post-hook: the app is installed and recorded, so a failure is only a
	// warning (the hook's own failure step has already been reported).
	if err := ins.runHook(ctx, name, postEv, manifest.Hooks, hookEnv); err != nil {
		res.HookWarnings = append(res.HookWarnings, fmt.Sprintf("%s failed: %v", postEv, err))
	}
	return res, nil
}

// Uninstall runs the recorded pre_uninstall hook, removes the app's binary
// and state record, then runs post_uninstall. A failing pre hook aborts
// before anything is removed; a failing post hook is returned as a warning
// in the second return value.
func (ins *Installer) Uninstall(ctx context.Context, name string) (rec state.Record, hookWarnings []string, err error) {
	installed, err := ins.State.Load()
	if err != nil {
		return state.Record{}, nil, err
	}
	rec, ok := installed[name]
	if !ok {
		return state.Record{}, nil, fmt.Errorf("%s is not installed", name)
	}
	env := []string{"CMAM_ACTION=uninstall", "CMAM_VERSION=" + rec.Version}
	if err := ins.runHook(ctx, name, hooks.PreUninstall, rec.Hooks, env); err != nil {
		return rec, nil, fmt.Errorf("uninstall aborted by pre_uninstall: %w", err)
	}
	if err := RemoveBinary(rec.BinaryPath); err != nil {
		return rec, nil, fmt.Errorf("removing %s: %w", rec.BinaryPath, err)
	}
	if err := ins.State.Remove(name); err != nil {
		return rec, nil, err
	}
	if err := ins.runHook(ctx, name, hooks.PostUninstall, rec.Hooks, env); err != nil {
		hookWarnings = append(hookWarnings, fmt.Sprintf("post_uninstall failed: %v", err))
	}
	return rec, hookWarnings, nil
}
