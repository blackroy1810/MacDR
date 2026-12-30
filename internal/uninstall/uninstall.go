package uninstall

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"macdr/internal/macos"
	"macdr/internal/safety"
)

// ListInstalledApps discovers applications in opts.AppDirs and measures each bundle's allocated bytes concurrently.
func ListInstalledApps(ctx context.Context, opts Options) []macos.AppBundle {
	o := opts.withDefaults()
	apps := macos.DiscoverApps(ctx, o.Runner, o.AppDirs, false)
	if len(apps) == 0 {
		return nil
	}

	workers := boundedWorkers(len(apps))
	type job struct {
		idx  int
		path string
	}
	ch := make(chan job, len(apps))
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				select {
				case <-ctx.Done():
					return
				default:
				}
				sz, _ := safety.PathSizeBytes(j.path)
				apps[j.idx].Bytes = sz
			}
		}()
	}
	for i, a := range apps {
		ch <- job{idx: i, path: a.Path}
	}
	close(ch)
	wg.Wait()
	sort.SliceStable(apps, func(i, j int) bool {
		if apps[i].Bytes != apps[j].Bytes {
			return apps[i].Bytes > apps[j].Bytes
		}
		ni, nj := strings.ToLower(apps[i].Name), strings.ToLower(apps[j].Name)
		if ni != nj {
			return ni < nj
		}
		return apps[i].Path < apps[j].Path
	})
	return apps
}

// PlanApp builds a 5-signal uninstallation plan for the application matching query.
func PlanApp(ctx context.Context, opts Options, query string) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	o := opts.withDefaults()
	q := strings.TrimSpace(query)
	if q == "" {
		return Plan{}, fmt.Errorf("empty app query")
	}

	// Reject explicit SIP system app paths up front.
	expandedQ := expandWithHome(o.HomeDir, q)
	if strings.HasPrefix(expandedQ, "/System/Applications") || strings.HasPrefix(expandedQ, "/System/Library") {
		return Plan{}, fmt.Errorf("refusing to uninstall SIP-protected Apple system app: %s", expandedQ)
	}

	apps := macos.DiscoverApps(ctx, o.Runner, o.AppDirs, false)
	sysApps := macos.DiscoverApps(ctx, o.Runner, o.SystemAppDirs, false)
	allApps := make([]macos.AppBundle, 0, len(apps)+len(sysApps))
	allApps = append(allApps, apps...)
	allApps = append(allApps, sysApps...)
	ownerIdx := NewOwnershipIndex(allApps)

	target, err := resolveTargetApp(ctx, o, apps, q)
	if err != nil {
		return Plan{}, err
	}
	if target.IsSystem || strings.HasPrefix(target.Path, "/System/") {
		return Plan{}, fmt.Errorf("refusing to uninstall SIP-protected Apple system app: %s", target.Path)
	}

	plan := Plan{App: target}
	ownerTokens := buildOwnerTokens(target)

	// Collect shared_guards locks up front (Signal 5) so we enforce them before adding system/pkg artifacts too.
	sharedProtectedPaths := make(map[string]bool)
	for _, g := range o.Config.SharedGuards {
		if !guardMatchesTarget(g.TargetApp, target) {
			continue
		}
		whenPath := expandWithHome(o.HomeDir, g.WhenAppInstalled)
		if whenPath == "" {
			continue
		}
		if _, statErr := os.Stat(whenPath); statErr != nil {
			continue
		}
		for _, pp := range g.ProtectedPaths {
			exp := expandWithHome(o.HomeDir, pp)
			if exp == "" {
				continue
			}
			sharedProtectedPaths[exp] = true
			plan.Protected = append(plan.Protected, ProtectedItem{
				Path:        exp,
				GuardSource: "shared_guard",
				Reason:      g.Reason,
			})
		}
	}

	var protectedList []string
	for p := range sharedProtectedPaths {
		protectedList = append(protectedList, p)
	}
	sort.Strings(protectedList)

	artifactsByPath := make(map[string]Artifact)
	addArtifact := func(art Artifact) {
		clean := filepath.Clean(art.Path)
		art.Path = clean
		if _, exists := artifactsByPath[clean]; exists {
			return
		}
		// Never add any artifact that equals, lies inside, or is a parent directory containing a protected path.
		for _, prot := range protectedList {
			if clean == prot || isSubpath(clean, prot) {
				return
			}
			if isSubpath(prot, clean) {
				return
			}
		}
		artifactsByPath[clean] = art
	}

	// Signal 3a: Homebrew Cask lookup.
	if caskMap, cerr := macos.QueryBrewCaskAppMap(ctx, o.Runner); cerr == nil {
		baseKey := strings.ToLower(filepath.Base(target.Path))
		if tok, ok := caskMap[baseKey]; ok {
			plan.BrewCaskToken = tok
		}
	}

	// Signal 1: .app bundle + Info.plist evidence in ~/Library and <SystemLibraryDir>.
	appReason := "application bundle"
	if plan.BrewCaskToken != "" {
		appReason = fmt.Sprintf("managed by brew cask %s", plan.BrewCaskToken)
	}
	addArtifact(Artifact{
		Path:         target.Path,
		Kind:         "app",
		Domain:       appDomain(target.Path, o.HomeDir),
		Mode:         safety.ModeTrash,
		Selected:     true,
		RequiresSudo: appRequiresSudo(target.Path),
		Reason:       appReason,
	})

	matchNames := candidateAppNames(target)
	bid := strings.TrimSpace(target.BundleID)
	userLib := filepath.Join(o.HomeDir, "Library")

	if o.HomeDir != "" {
		// Directories accepting BundleID and safe AppName matches.
		nameAndIDDirs := []struct {
			rel  string
			kind string
			mode safety.DeleteMode
		}{
			{"Application Support", "support", safety.ModeTrash},
			{"Caches", "cache", safety.ModeDirect},
			{"Logs", "logs", safety.ModeDirect},
		}
		for _, spec := range nameAndIDDirs {
			base := filepath.Join(userLib, spec.rel)
			if bid != "" {
				tryAddExisting(base, bid, spec.kind, "user", spec.mode, false, "BundleID match", addArtifact)
				if spec.rel == "Caches" {
					addGlobMatchesFiltered(filepath.Join(base, bid+".*"), spec.kind, "user", spec.mode, false, "BundleID helper cache", target, ownerIdx, addArtifact)
				}
			}
			for _, nm := range matchNames {
				tryAddExisting(base, nm, spec.kind, "user", spec.mode, false, "AppName match", addArtifact)
			}
		}

		// Directories accepting exact BundleID only.
		if bid != "" {
			idOnlyDirs := []struct {
				rel  string
				kind string
				mode safety.DeleteMode
			}{
				{"Containers", "container", safety.ModeTrash},
				{"HTTPStorages", "http_storage", safety.ModeDirect},
				{"WebKit", "webkit", safety.ModeDirect},
				{"Application Scripts", "scripts", safety.ModeTrash},
			}
			for _, spec := range idOnlyDirs {
				base := filepath.Join(userLib, spec.rel)
				tryAddExisting(base, bid, spec.kind, "user", spec.mode, false, "BundleID match", addArtifact)
			}

			tryAddExisting(filepath.Join(userLib, "Saved Application State"), bid+".savedState", "saved_state", "user", safety.ModeDirect, false, "BundleID match", addArtifact)
			tryAddExisting(filepath.Join(userLib, "HTTPStorages"), bid+".binarycookies", "http_storage", "user", safety.ModeDirect, false, "BundleID match", addArtifact)
			tryAddExisting(filepath.Join(userLib, "Cookies"), bid+".binarycookies", "cookies", "user", safety.ModeDirect, false, "BundleID match", addArtifact)

			// Preferences: exact + glob BundleID.*.plist + ByHost.
			prefsDir := filepath.Join(userLib, "Preferences")
			tryAddExisting(prefsDir, bid+".plist", "preferences", "user", safety.ModeTrash, false, "BundleID plist", addArtifact)
			addGlobMatchesFiltered(filepath.Join(prefsDir, bid+".*.plist"), "preferences", "user", safety.ModeTrash, false, "BundleID helper plist", target, ownerIdx, addArtifact)
			addGlobMatchesFiltered(filepath.Join(prefsDir, "ByHost", bid+".*.plist"), "preferences", "user", safety.ModeTrash, false, "BundleID ByHost plist", target, ownerIdx, addArtifact)
		}
	}

	// System Application Support (checked against shared_guards via addArtifact).
	sysAppSup := filepath.Join(o.SystemLibraryDir, "Application Support")
	sysCandidates := make([]string, 0, len(matchNames)+1)
	if bid != "" {
		sysCandidates = append(sysCandidates, bid)
	}
	sysCandidates = append(sysCandidates, matchNames...)
	for _, nm := range sysCandidates {
		p := filepath.Join(sysAppSup, nm)
		if _, statErr := os.Lstat(p); statErr != nil {
			continue
		}
		if containsProtectedDescendant(p, protectedList) {
			// Never delete parent directory; only offer safe direct non-protected siblings.
			if entries, rerr := os.ReadDir(p); rerr == nil {
				for _, e := range entries {
					child := filepath.Join(p, e.Name())
					addArtifact(Artifact{
						Path:         child,
						Kind:         "support",
						Domain:       "system",
						Mode:         safety.ModeTrash,
						Selected:     true,
						RequiresSudo: true,
						Reason:       "system app support (protected siblings excluded)",
					})
				}
			}
			continue
		}
		addArtifact(Artifact{
			Path:         p,
			Kind:         "support",
			Domain:       "system",
			Mode:         safety.ModeTrash,
			Selected:     true,
			RequiresSudo: true,
			Reason:       "system app support",
		})
	}

	// Signal 2: fail-closed codesign TeamID reference counting for Group Containers.
	teamID, targetCSErr := macos.QueryCodesignTeamID(ctx, o.Runner, target.Path)
	if targetCSErr == nil {
		target.TeamID = teamID
		plan.App.TeamID = teamID
		plan.TeamID = teamID
	}
	if targetCSErr == nil && teamID != "" && o.HomeDir != "" {
		gcMatches, _ := filepath.Glob(filepath.Join(o.HomeDir, "Library", "Group Containers", teamID+".*"))
		sort.Strings(gcMatches)
		if len(gcMatches) > 0 {
			siblings, uncertain, sibErr := findTeamIDSiblings(ctx, o.Runner, allApps, target.Path, teamID)
			if sibErr != nil {
				return Plan{}, sibErr
			}
			plan.TeamSiblings = siblings
			if len(siblings) > 0 {
				reason := fmt.Sprintf("shared Group Container protected (TeamID %s used by: %s)", teamID, strings.Join(siblings, ", "))
				for _, gc := range gcMatches {
					plan.Protected = append(plan.Protected, ProtectedItem{
						Path:        filepath.Clean(gc),
						GuardSource: "team_id_sibling",
						Reason:      reason,
					})
				}
			} else if len(uncertain) > 0 {
				reason := fmt.Sprintf("Group Container preserved fail-closed (codesign failed for: %s)", strings.Join(uncertain, ", "))
				for _, gc := range gcMatches {
					plan.Protected = append(plan.Protected, ProtectedItem{
						Path:        filepath.Clean(gc),
						GuardSource: "team_id_uncertain",
						Reason:      reason,
					})
				}
			} else {
				for _, gc := range gcMatches {
					addArtifact(Artifact{
						Path:     gc,
						Kind:     "group_container",
						Domain:   "user",
						Mode:     safety.ModeTrash,
						Selected: true,
						Reason:   fmt.Sprintf("TeamID %s Group Container (refcount=1)", teamID),
					})
				}
			}
		}
	}

	// Signal 3b: pkgutil receipts (--only-files + filtered owned --only-dirs, default unselected).
	if bid != "" {
		gate := o.makeGate(true, protectedList)
		if receipts, rerr := macos.QueryPkgReceipts(ctx, o.Runner, bid, ownerTokens); rerr == nil {
			for _, rec := range receipts {
				if _, claimed := ownerIdx.ClaimedByOtherApp(rec.PackageID, target); claimed {
					continue
				}
				plan.PkgReceipts = append(plan.PkgReceipts, rec.PackageID)
				candidates := make([]string, 0, len(rec.Dirs)+len(rec.Files))
				candidates = append(candidates, rec.Dirs...)
				candidates = append(candidates, rec.Files...)
				for _, f := range candidates {
					cf := filepath.Clean(f)
					if cf == target.Path || isSubpath(cf, target.Path) {
						continue
					}
					if ownerIdx.IsInsideOtherAppBundle(cf, target) {
						continue
					}
					if _, claimed := ownerIdx.ClaimedByOtherApp(filepath.Base(cf), target); claimed {
						continue
					}
					parent := filepath.Dir(cf)
					if parent == "/usr/local/bin" || parent == "/opt/homebrew/bin" {
						if !matchesSharedBinName(cf, target) {
							continue
						}
					}
					if _, statErr := os.Lstat(cf); statErr != nil {
						continue
					}
					if _, verr := gate.ValidatePath(cf); verr != nil {
						continue
					}
					addArtifact(Artifact{
						Path:         cf,
						Kind:         "pkg_file",
						Domain:       appDomain(cf, o.HomeDir),
						Mode:         safety.ModeTrash,
						Selected:     false, // opt-in for pkg_file artifacts
						RequiresSudo: requiresSudo(cf, o.HomeDir),
						Reason:       fmt.Sprintf("pkgutil receipt %s", rec.PackageID),
					})
				}
			}
		}
	}

	// Signal 4: running process, LaunchAgents/LaunchDaemons (strict token-boundary match), dangling CLI symlinks.
	plan.RunningProcess = isAppRunning(o.ProcessChecker, target)

	if bid != "" {
		if o.HomeDir != "" {
			userLA := matchLaunchdPlists(filepath.Join(userLib, "LaunchAgents"), bid, target, ownerIdx)
			for _, p := range userLA {
				label := macos.ReadLaunchdLabel(ctx, o.Runner, p)
				addArtifact(Artifact{
					Path:         p,
					Kind:         "launch_agent",
					Domain:       "user",
					Mode:         safety.ModeTrash,
					Selected:     true,
					Reason:       "user LaunchAgent",
					LaunchdLabel: label,
				})
			}
		}

		sysLA := matchLaunchdPlists(filepath.Join(o.SystemLibraryDir, "LaunchAgents"), bid, target, ownerIdx)
		for _, p := range sysLA {
			label := macos.ReadLaunchdLabel(ctx, o.Runner, p)
			addArtifact(Artifact{
				Path:         p,
				Kind:         "launch_agent",
				Domain:       "system",
				Mode:         safety.ModeTrash,
				Selected:     true,
				RequiresSudo: true,
				Reason:       "system LaunchAgent",
				LaunchdLabel: label,
			})
		}

		sysLD := matchLaunchdPlists(filepath.Join(o.SystemLibraryDir, "LaunchDaemons"), bid, target, ownerIdx)
		for _, p := range sysLD {
			label := macos.ReadLaunchdLabel(ctx, o.Runner, p)
			addArtifact(Artifact{
				Path:         p,
				Kind:         "launch_daemon",
				Domain:       "system",
				Mode:         safety.ModeTrash,
				Selected:     true,
				RequiresSudo: true,
				Reason:       "system LaunchDaemon",
				LaunchdLabel: label,
			})
		}
	}

	for _, sym := range findCLISymlinks(o.BinDirs, target.Path) {
		addArtifact(Artifact{
			Path:     sym,
			Kind:     "cli_symlink",
			Domain:   appDomain(sym, o.HomeDir),
			Mode:     safety.ModeDirect,
			Selected: true,
			Reason:   "CLI symlink pointing into app bundle",
		})
	}

	// Measure artifacts concurrently and sort (.app first, then descending by Bytes).
	artifacts := make([]Artifact, 0, len(artifactsByPath))
	for _, a := range artifactsByPath {
		artifacts = append(artifacts, a)
	}
	measureArtifacts(ctx, artifacts)

	var total uint64
	for _, a := range artifacts {
		total += a.Bytes
	}
	sort.Slice(artifacts, func(i, j int) bool {
		if (artifacts[i].Kind == "app") != (artifacts[j].Kind == "app") {
			return artifacts[i].Kind == "app"
		}
		if artifacts[i].Bytes != artifacts[j].Bytes {
			return artifacts[i].Bytes > artifacts[j].Bytes
		}
		return artifacts[i].Path < artifacts[j].Path
	})

	plan.Artifacts = artifacts
	plan.TotalBytes = total
	return plan, nil
}

// SelectionNeedsSudo returns a deduplicated description list of selected
// uninstall actions that require administrator (sudo) privileges.
func SelectionNeedsSudo(opts Options, plan Plan, selectedPaths map[string]bool) []string {
	o := opts.withDefaults()
	isSelected := func(art Artifact) bool {
		if selectedPaths != nil {
			return selectedPaths[art.Path]
		}
		return art.Selected
	}
	seen := make(map[string]bool)
	var out []string
	add := func(label string) {
		if label == "" || seen[label] {
			return
		}
		seen[label] = true
		out = append(out, label)
	}

	appSelected := false
	for _, art := range plan.Artifacts {
		if !isSelected(art) {
			continue
		}
		if art.Kind == "app" {
			appSelected = true
		}
		if art.RequiresSudo {
			add(art.Path)
		}
	}
	if appSelected {
		ownerTokens := buildOwnerTokens(plan.App)
		wrapperDir := findEmptyAppWrapperDir(plan.App.Path, o.HomeDir, o.AppDirs, filepath.Clean(plan.App.Path))
		if wrapperDir != "" && o.HomeDir != "" && !isSubpath(wrapperDir, o.HomeDir) && !matchesWrapperOwner(wrapperDir, ownerTokens) {
			wrapperDir = ""
		}
		if wrapperDir != "" && requiresSudo(wrapperDir, o.HomeDir) {
			add(wrapperDir)
		}
		for _, pkgID := range plan.PkgReceipts {
			add(fmt.Sprintf("pkgutil --forget %s", pkgID))
		}
	}
	return out
}

// ExecutePlan executes (or previews when DryRun=true) the selected artifacts in a Plan.
func ExecutePlan(ctx context.Context, opts Options, plan Plan, selectedPaths map[string]bool) ExecReport {
	o := opts.withDefaults()
	effectiveDryRun := o.DryRun || (o.Gate != nil && o.Gate.DryRun)

	extraBlocked := make([]string, 0, len(plan.Protected))
	for _, p := range plan.Protected {
		extraBlocked = append(extraBlocked, p.Path)
	}
	gate := o.makeGate(effectiveDryRun, extraBlocked)

	rep := ExecReport{
		App:       plan.App,
		DryRun:    effectiveDryRun,
		Purge:     o.Purge,
		Protected: plan.Protected,
	}

	isSelected := func(art Artifact) bool {
		if selectedPaths != nil {
			return selectedPaths[art.Path]
		}
		return art.Selected
	}

	// 1. Gracefully quit running app before removing files (live mode only), polling up to QuitWaitTimeout.
	stillRunningAfterQuit := false
	if plan.RunningProcess {
		if effectiveDryRun {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("dry-run: would quit running process %q via osascript", plan.App.Name))
		} else {
			script := fmt.Sprintf(`tell application %q to quit`, plan.App.Name)
			if _, err := o.Runner.Run(ctx, "osascript", "-e", script); err != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("graceful quit of %q failed: %v", plan.App.Name, err))
			}
			deadline := time.Now().Add(o.QuitWaitTimeout)
			for isAppRunning(o.ProcessChecker, plan.App) {
				if time.Now().After(deadline) {
					stillRunningAfterQuit = true
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("process still running after quit timeout (%s); skipping user data artifacts", o.QuitWaitTimeout))
					break
				}
				select {
				case <-ctx.Done():
					stillRunningAfterQuit = true
					rep.Warnings = append(rep.Warnings, "canceled while waiting for process to quit; skipping user data artifacts")
				case <-time.After(o.QuitPollInterval):
				}
				if stillRunningAfterQuit {
					break
				}
			}
		}
	}

	if err := ctx.Err(); err != nil {
		rep.Warnings = append(rep.Warnings, "aborted: "+err.Error())
		return rep
	}

	// 2. Bootout selected LaunchAgents / LaunchDaemons before removing their plists.
	hasRoot := os.Geteuid() == 0 || o.SudoAuthenticated
	for _, art := range plan.Artifacts {
		if !isSelected(art) {
			continue
		}
		if art.Kind != "launch_agent" && art.Kind != "launch_daemon" {
			continue
		}
		if art.RequiresSudo {
			if effectiveDryRun {
				rep.BootoutActions = append(rep.BootoutActions, fmt.Sprintf("dry_run: sudo launchctl bootout system %s", art.Path))
				continue
			}
			if !hasRoot {
				continue
			}
			var err error
			if os.Geteuid() == 0 {
				_, err = o.Runner.Run(ctx, "launchctl", "bootout", "system", art.Path)
			} else {
				_, err = o.Runner.Run(ctx, "sudo", "-n", "launchctl", "bootout", "system", art.Path)
			}
			if err != nil {
				rep.BootoutActions = append(rep.BootoutActions, fmt.Sprintf("warn: launchctl bootout system %s (%v)", art.Path, err))
			} else {
				rep.BootoutActions = append(rep.BootoutActions, fmt.Sprintf("bootout: system %s", art.Path))
			}
			continue
		}
		domain := macos.FormatLaunchctlDomain()
		if effectiveDryRun {
			rep.BootoutActions = append(rep.BootoutActions, fmt.Sprintf("dry_run: launchctl bootout %s %s", domain, art.Path))
			continue
		}
		if _, err := o.Runner.Run(ctx, "launchctl", "bootout", domain, art.Path); err != nil {
			rep.BootoutActions = append(rep.BootoutActions, fmt.Sprintf("warn: launchctl bootout %s %s (%v)", domain, art.Path, err))
		} else {
			rep.BootoutActions = append(rep.BootoutActions, fmt.Sprintf("bootout: %s %s", domain, art.Path))
		}
	}

	// 3. Delegate Homebrew Cask removal when applicable.
	skipAppGate := false
	appRemoved := false
	var appSelected bool
	for _, art := range plan.Artifacts {
		if art.Kind == "app" && isSelected(art) {
			appSelected = true
			break
		}
	}
	if plan.BrewCaskToken != "" && appSelected {
		if effectiveDryRun {
			rep.BrewAction = fmt.Sprintf("dry_run: brew uninstall --cask %s", plan.BrewCaskToken)
		} else {
			res, err := o.Runner.Run(ctx, "brew", "uninstall", "--cask", plan.BrewCaskToken)
			if err != nil {
				rep.BrewAction = fmt.Sprintf("error: brew uninstall --cask %s (%v)", plan.BrewCaskToken, err)
				msg := strings.TrimSpace(res.Stderr)
				if msg != "" {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("brew uninstall failed: %s", msg))
				} else {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("brew uninstall failed: %v", err))
				}
				skipAppGate = true
			} else {
				rep.BrewAction = "uninstalled"
				if _, statErr := os.Lstat(plan.App.Path); os.IsNotExist(statErr) {
					skipAppGate = true
					appRemoved = true
					for _, art := range plan.Artifacts {
						if art.Kind == "app" {
							rep.TotalReclaimedBytes += art.Bytes
							break
						}
					}
				}
			}
		}
	}

	// 4. Execute selected artifacts exclusively through safety.Gate.
	ownerTokens := buildOwnerTokens(plan.App)
	for _, art := range plan.Artifacts {
		if err := ctx.Err(); err != nil {
			rep.Warnings = append(rep.Warnings, "aborted: "+err.Error())
			return rep
		}
		if !isSelected(art) {
			continue
		}
		if art.Kind == "app" && skipAppGate {
			continue
		}
		mode := effectiveMode(art.Mode, o.Purge)
		// Never permanently purge system-domain files/dirs (except CLI symlinks).
		if art.Domain == "system" && art.Kind != "cli_symlink" {
			mode = safety.ModeTrash
		}
		if stillRunningAfterQuit && isUserDataKind(art.Kind) {
			rep.Mutations = append(rep.Mutations, safety.MutationResult{
				Path:     art.Path,
				Mode:     mode,
				Category: art.Kind,
				Reason:   art.Reason,
				Bytes:    art.Bytes,
				Status:   safety.ActionSkipped,
				Message:  "process still running after quit timeout",
			})
			continue
		}
		if art.RequiresSudo && !effectiveDryRun && !hasRoot {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("skipped privileged item (requires sudo): %s", art.Path))
			rep.Mutations = append(rep.Mutations, safety.MutationResult{
				Path:     art.Path,
				Mode:     mode,
				Category: art.Kind,
				Reason:   art.Reason,
				Bytes:    art.Bytes,
				Status:   safety.ActionSkipped,
				Message:  "requires sudo privileges",
			})
			continue
		}

		res := gate.Execute(safety.MutationItem{
			Path:         art.Path,
			Mode:         mode,
			Category:     art.Kind,
			Reason:       art.Reason,
			OwnerTokens:  ownerTokens,
			RequiresSudo: art.RequiresSudo,
		})
		rep.Mutations = append(rep.Mutations, res)
		if res.Status == safety.ActionDeleted || res.Status == safety.ActionTrashed || res.Status == safety.ActionDryRun {
			rep.TotalReclaimedBytes += res.Bytes
		}
		if art.Kind == "app" && (res.Status == safety.ActionTrashed || res.Status == safety.ActionDeleted) {
			appRemoved = true
		}
	}

	// 4b. Clean up empty app wrapper parent directories beneath AppDirs (never touching AppDirs roots).
	if (effectiveDryRun && appSelected) || (!effectiveDryRun && appRemoved) {
		ignorePath := ""
		if effectiveDryRun {
			ignorePath = filepath.Clean(plan.App.Path)
		}
		wrapperDir := findEmptyAppWrapperDir(plan.App.Path, o.HomeDir, o.AppDirs, ignorePath)
		if wrapperDir != "" && o.HomeDir != "" && !isSubpath(wrapperDir, o.HomeDir) && !matchesWrapperOwner(wrapperDir, ownerTokens) {
			wrapperDir = ""
		}
		if wrapperDir != "" {
			wrapperNeedsSudo := requiresSudo(wrapperDir, o.HomeDir)
			if wrapperNeedsSudo && !effectiveDryRun && !hasRoot {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("skipped privileged item (requires sudo): %s", wrapperDir))
				rep.Mutations = append(rep.Mutations, safety.MutationResult{
					Path:     wrapperDir,
					Mode:     safety.ModeTrash,
					Category: "empty_wrapper_dir",
					Reason:   "empty app wrapper directory",
					Status:   safety.ActionSkipped,
					Message:  "requires sudo privileges",
				})
			} else {
				res := gate.Execute(safety.MutationItem{
					Path:         wrapperDir,
					Mode:         safety.ModeTrash,
					Category:     "empty_wrapper_dir",
					Reason:       "empty app wrapper directory",
					OwnerTokens:  ownerTokens,
					RequiresSudo: wrapperNeedsSudo,
				})
				rep.Mutations = append(rep.Mutations, res)
				if res.Status == safety.ActionDeleted || res.Status == safety.ActionTrashed || res.Status == safety.ActionDryRun {
					rep.TotalReclaimedBytes += res.Bytes
				}
			}
		}
	}

	// 5. Handle pkgutil receipts forget (only when the app bundle itself was selected and removed/previewed).
	if appSelected && (effectiveDryRun || appRemoved) {
		for _, pkgID := range plan.PkgReceipts {
			if effectiveDryRun {
				rep.PkgForgetActions = append(rep.PkgForgetActions, fmt.Sprintf("dry_run: sudo pkgutil --forget %s", pkgID))
			} else if os.Geteuid() == 0 {
				if _, err := o.Runner.Run(ctx, "pkgutil", "--forget", pkgID); err != nil {
					rep.PkgForgetActions = append(rep.PkgForgetActions, fmt.Sprintf("error: pkgutil --forget %s (%v)", pkgID, err))
				} else {
					rep.PkgForgetActions = append(rep.PkgForgetActions, fmt.Sprintf("forgot: %s", pkgID))
				}
			} else if o.SudoAuthenticated {
				if _, err := o.Runner.Run(ctx, "sudo", "-n", "pkgutil", "--forget", pkgID); err != nil {
					rep.PkgForgetActions = append(rep.PkgForgetActions, fmt.Sprintf("error: pkgutil --forget %s (%v)", pkgID, err))
				} else {
					rep.PkgForgetActions = append(rep.PkgForgetActions, fmt.Sprintf("forgot: %s", pkgID))
				}
			} else {
				rep.PkgForgetActions = append(rep.PkgForgetActions, fmt.Sprintf("hint: sudo pkgutil --forget %s", pkgID))
			}
		}
	}

	return rep
}

func findEmptyAppWrapperDir(appPath, homeDir string, appDirs []string, ignorePath string) string {
	cleanApp := filepath.Clean(appPath)
	appRoot := ""
	for _, d := range appDirs {
		cand := filepath.Clean(expandWithHome(homeDir, d))
		if cand == "" || cand == "." {
			continue
		}
		if isSubpath(cleanApp, cand) && len(cand) > len(appRoot) {
			appRoot = cand
		}
	}
	if appRoot == "" || filepath.Dir(cleanApp) == appRoot {
		return ""
	}

	highest := ""
	cur := filepath.Dir(cleanApp)
	for cur != appRoot && isSubpath(cur, appRoot) {
		fi, err := os.Lstat(cur)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			break
		}
		entries, err := os.ReadDir(cur)
		if err != nil {
			break
		}
		empty := true
		for _, e := range entries {
			entryPath := filepath.Clean(filepath.Join(cur, e.Name()))
			if ignorePath != "" && entryPath == ignorePath {
				continue
			}
			if highest != "" && entryPath == highest {
				continue
			}
			if !e.IsDir() && e.Type()&os.ModeSymlink == 0 && (e.Name() == ".DS_Store" || e.Name() == ".localized") {
				continue
			}
			empty = false
			break
		}
		if !empty {
			break
		}
		highest = cur
		cur = filepath.Dir(cur)
	}
	return highest
}

func matchesWrapperOwner(clean string, ownerTokens []string) bool {
	if len(ownerTokens) == 0 {
		return false
	}
	base := strings.ToLower(strings.TrimSpace(filepath.Base(clean)))
	if base == "" {
		return false
	}
	baseSegs := strings.FieldsFunc(base, func(r rune) bool {
		return r == '.' || r == '-' || r == '_' || r == ' '
	})
	baseCompact := compactToken(base)

	for _, raw := range ownerTokens {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if len(tok) < 3 {
			continue
		}
		if base == tok {
			return true
		}
		if len(tok) < 4 {
			continue
		}
		if strings.HasPrefix(base, tok+".") ||
			strings.HasPrefix(base, tok+"-") ||
			strings.HasPrefix(base, tok+"_") ||
			strings.HasPrefix(base, tok+" ") {
			return true
		}
		for _, seg := range baseSegs {
			if seg == tok {
				return true
			}
		}
		tokCompact := compactToken(tok)
		if len(baseCompact) >= 4 && len(tokCompact) >= 4 && baseCompact == tokCompact {
			return true
		}
	}
	return false
}

func resolveTargetApp(ctx context.Context, o Options, apps []macos.AppBundle, query string) (macos.AppBundle, error) {
	exp := expandWithHome(o.HomeDir, query)
	ql := strings.ToLower(strings.TrimSpace(query))
	qlNoExt := strings.TrimSuffix(ql, ".app")

	// 1. Exact path match (even if outside AppDirs).
	for _, a := range apps {
		if filepath.Clean(a.Path) == exp {
			return a, nil
		}
	}
	if strings.HasSuffix(strings.ToLower(exp), ".app") {
		if fi, err := os.Stat(exp); err == nil && fi.IsDir() {
			return macos.InspectAppBundle(ctx, o.Runner, exp, false)
		}
	}

	// 2. Exact BundleID match.
	for _, a := range apps {
		if a.BundleID != "" && strings.EqualFold(a.BundleID, ql) {
			return a, nil
		}
	}

	// 3. Exact Name or .app basename match.
	var exactMatches []macos.AppBundle
	for _, a := range apps {
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(a.Path), ".app"))
		if strings.EqualFold(a.Name, ql) || strings.EqualFold(a.Name, qlNoExt) || base == qlNoExt {
			exactMatches = append(exactMatches, a)
		}
	}
	if len(exactMatches) == 1 {
		return exactMatches[0], nil
	}
	if len(exactMatches) > 1 {
		labels := make([]string, 0, len(exactMatches))
		for _, m := range exactMatches {
			labels = append(labels, fmt.Sprintf("%s (%s)", m.Name, m.Path))
		}
		return macos.AppBundle{}, fmt.Errorf("ambiguous app query %q matches multiple apps: %s (pass an explicit path or BundleID)", query, strings.Join(labels, ", "))
	}

	// 4. Unique substring match.
	var matches []macos.AppBundle
	for _, a := range apps {
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(a.Path), ".app"))
		if strings.Contains(strings.ToLower(a.Name), qlNoExt) ||
			strings.Contains(base, qlNoExt) ||
			strings.Contains(strings.ToLower(a.BundleID), ql) {
			matches = append(matches, a)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		labels := make([]string, 0, len(matches))
		for _, m := range matches {
			labels = append(labels, fmt.Sprintf("%s (%s)", m.Name, m.Path))
		}
		return macos.AppBundle{}, fmt.Errorf("ambiguous app query %q matches multiple apps: %s (pass an explicit path or BundleID)", query, strings.Join(labels, ", "))
	}
	return macos.AppBundle{}, fmt.Errorf("application not found: %s", query)
}

func findTeamIDSiblings(ctx context.Context, r macos.Runner, apps []macos.AppBundle, targetPath, teamID string) (siblings []string, uncertain []string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var others []macos.AppBundle
	cleanTarget := filepath.Clean(targetPath)
	for _, a := range apps {
		if filepath.Clean(a.Path) == cleanTarget {
			continue
		}
		others = append(others, a)
	}
	if len(others) == 0 {
		return nil, nil, nil
	}

	teamIDs := make([]string, len(others))
	failed := make([]bool, len(others))
	workers := boundedWorkers(len(others))
	ch := make(chan int, len(others))
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range ch {
				select {
				case <-ctx.Done():
					return
				default:
				}
				tid, qerr := macos.QueryCodesignTeamID(ctx, r, others[idx].Path)
				if qerr != nil {
					failed[idx] = true
					continue
				}
				teamIDs[idx] = tid
			}
		}()
	}
	for i := range others {
		ch <- i
	}
	close(ch)
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	for i, tid := range teamIDs {
		if failed[i] {
			uncertain = append(uncertain, others[i].Name)
		} else if tid == teamID {
			siblings = append(siblings, others[i].Name)
		}
	}
	sort.Strings(siblings)
	sort.Strings(uncertain)
	return siblings, uncertain, nil
}

func findCLISymlinks(binDirs []string, appPath string) []string {
	cleanApp := filepath.Clean(appPath)
	var out []string
	for _, dir := range binDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			linkPath := filepath.Join(dir, e.Name())
			target, err := os.Readlink(linkPath)
			if err != nil {
				continue
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(dir, target)
			}
			target = filepath.Clean(target)
			resolved := target
			if r, err := filepath.EvalSymlinks(linkPath); err == nil {
				resolved = filepath.Clean(r)
			}
			if target == cleanApp || isSubpath(target, cleanApp) || resolved == cleanApp || isSubpath(resolved, cleanApp) {
				out = append(out, linkPath)
			}
		}
	}
	sort.Strings(out)
	return out
}

func tryAddExisting(base, name, kind, domain string, mode safety.DeleteMode, sudo bool, reason string, add func(Artifact)) {
	p := filepath.Join(base, name)
	if _, err := os.Lstat(p); err != nil {
		return
	}
	add(Artifact{
		Path:         p,
		Kind:         kind,
		Domain:       domain,
		Mode:         mode,
		Selected:     true,
		RequiresSudo: sudo,
		Reason:       reason,
	})
}

func addGlobMatchesFiltered(pattern, kind, domain string, mode safety.DeleteMode, sudo bool, reason string, target macos.AppBundle, idx OwnershipIndex, add func(Artifact)) {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return
	}
	sort.Strings(matches)
	for _, p := range matches {
		if _, claimed := idx.ClaimedByOtherApp(filepath.Base(p), target); claimed {
			continue
		}
		add(Artifact{
			Path:         p,
			Kind:         kind,
			Domain:       domain,
			Mode:         mode,
			Selected:     true,
			RequiresSudo: sudo,
			Reason:       reason,
		})
	}
}

func isUserDataKind(kind string) bool {
	switch kind {
	case "support", "container", "group_container", "preferences", "scripts":
		return true
	default:
		return false
	}
}

var genericAppNameBlock = map[string]bool{
	"apple":               true,
	"google":              true,
	"microsoft":           true,
	"library":             true,
	"system":              true,
	"caches":              true,
	"preferences":         true,
	"containers":          true,
	"logs":                true,
	"application support": true,
}

func candidateAppNames(app macos.AppBundle) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if len(s) < 3 {
			return
		}
		low := strings.ToLower(s)
		if genericAppNameBlock[low] || seen[low] {
			return
		}
		seen[low] = true
		out = append(out, s)
	}
	add(app.Name)
	add(strings.TrimSuffix(filepath.Base(app.Path), ".app"))
	return out
}

func guardMatchesTarget(guardTarget string, app macos.AppBundle) bool {
	gt := strings.ToLower(strings.TrimSpace(guardTarget))
	if gt == "" {
		return false
	}
	gtNoExt := strings.TrimSuffix(gt, ".app")
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(app.Path), ".app"))
	return strings.EqualFold(app.Name, gtNoExt) ||
		strings.EqualFold(app.BundleID, gt) ||
		base == gtNoExt
}

func containsProtectedDescendant(dir string, protected []string) bool {
	for _, p := range protected {
		if isSubpath(p, dir) {
			return true
		}
	}
	return false
}

func isAppRunning(pc safety.ProcessChecker, app macos.AppBundle) bool {
	if pc == nil {
		return false
	}
	for _, name := range []string{app.Executable, app.Name} {
		if strings.TrimSpace(name) == "" {
			continue
		}
		if running, err := pc.IsRunning(name); err == nil && running {
			return true
		}
	}
	return false
}

func effectiveMode(defaultMode safety.DeleteMode, purge bool) safety.DeleteMode {
	if purge {
		return safety.ModeDirect
	}
	return defaultMode
}

func appDomain(path, home string) string {
	if home != "" && (path == home || isSubpath(path, home)) {
		return "user"
	}
	return "system"
}

func requiresSudo(path, home string) bool {
	if home != "" && isSubpath(path, home) {
		return false
	}
	return true
}

func appRequiresSudo(appPath string) bool {
	if os.Geteuid() == 0 {
		return false
	}
	clean := filepath.Clean(appPath)
	if fi, err := os.Lstat(clean); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid == 0 {
			return true
		}
	}
	parent := filepath.Dir(clean)
	if syscall.Access(parent, 0x2) != nil {
		return true
	}
	return false
}

func buildIgnoreSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		t := strings.ToLower(strings.TrimSpace(n))
		if t != "" {
			set[t] = true
		}
	}
	return set
}

func measureArtifacts(ctx context.Context, artifacts []Artifact) {
	if len(artifacts) == 0 {
		return
	}
	workers := boundedWorkers(len(artifacts))
	ch := make(chan int, len(artifacts))
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range ch {
				select {
				case <-ctx.Done():
					return
				default:
				}
				sz, _ := safety.PathSizeBytes(artifacts[idx].Path)
				artifacts[idx].Bytes = sz
			}
		}()
	}
	for i := range artifacts {
		ch <- i
	}
	close(ch)
	wg.Wait()
}

func boundedWorkers(n int) int {
	w := runtime.NumCPU()
	if w < 4 {
		w = 4
	}
	if w > 8 {
		w = 8
	}
	if w > n {
		w = n
	}
	if w < 1 {
		w = 1
	}
	return w
}
