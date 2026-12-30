package macos

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// AppBundle captures macOS application identity metadata extracted from Info.plist and codesign.
type AppBundle struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	BundleID   string `json:"bundle_id"`
	Executable string `json:"executable,omitempty"`
	Version    string `json:"version,omitempty"`
	TeamID     string `json:"team_id,omitempty"`
	Bytes      uint64 `json:"bytes"`
	IsSystem   bool   `json:"is_system,omitempty"`
}

// PkgReceipt describes a macOS installer package receipt tracked by `pkgutil`.
type PkgReceipt struct {
	PackageID string   `json:"package_id"`
	Volume    string   `json:"volume,omitempty"`
	Location  string   `json:"location,omitempty"`
	Files     []string `json:"files,omitempty"`
	Dirs      []string `json:"dirs,omitempty"`
}

// DefaultAppDirs returns the standard macOS application search directories for a given home directory.
func DefaultAppDirs(homeDir string) []string {
	dirs := []string{
		"/Applications",
		"/Applications/Utilities",
	}
	if strings.TrimSpace(homeDir) != "" {
		dirs = append(dirs, filepath.Join(filepath.Clean(homeDir), "Applications"))
	}
	return dirs
}

// DefaultSystemAppDirs returns SIP-protected Apple system application directories (used for indexing only).
func DefaultSystemAppDirs() []string {
	return []string{
		"/System/Applications",
		"/System/Applications/Utilities",
	}
}

// DefaultInputMethodDirs returns macOS Input Method bundle directories (used for read-only orphan indexing only).
func DefaultInputMethodDirs(systemLibDir, homeDir string) []string {
	var dirs []string
	if strings.TrimSpace(systemLibDir) != "" {
		dirs = append(dirs, filepath.Join(filepath.Clean(systemLibDir), "Input Methods"))
	}
	if strings.TrimSpace(homeDir) != "" {
		dirs = append(dirs, filepath.Join(filepath.Clean(homeDir), "Library", "Input Methods"))
	}
	return dirs
}

// InspectAppBundle reads Info.plist metadata (with fallback to `defaults read`) and optional codesign TeamID.
func InspectAppBundle(ctx context.Context, r Runner, appPath string, includeCodesign bool) (AppBundle, error) {
	clean := filepath.Clean(appPath)
	base := strings.TrimSuffix(filepath.Base(clean), ".app")
	app := AppBundle{
		Path:     clean,
		Name:     base,
		IsSystem: strings.HasPrefix(clean, "/System/"),
	}

	plistPath := filepath.Join(clean, "Contents", "Info.plist")
	if data, err := ReadPlistJSON(ctx, r, plistPath); err == nil {
		var meta struct {
			BundleID    string `json:"CFBundleIdentifier"`
			DisplayName string `json:"CFBundleDisplayName"`
			BundleName  string `json:"CFBundleName"`
			Executable  string `json:"CFBundleExecutable"`
			Version     string `json:"CFBundleShortVersionString"`
		}
		if json.Unmarshal(data, &meta) == nil {
			app.BundleID = strings.TrimSpace(meta.BundleID)
			app.Executable = strings.TrimSpace(meta.Executable)
			app.Version = strings.TrimSpace(meta.Version)
			if strings.TrimSpace(meta.DisplayName) != "" {
				app.Name = strings.TrimSpace(meta.DisplayName)
			} else if strings.TrimSpace(meta.BundleName) != "" {
				app.Name = strings.TrimSpace(meta.BundleName)
			}
		}
	}

	// Fallback if Info.plist had binary keys that `plutil -convert json` rejected.
	if app.BundleID == "" {
		if res, err := r.Run(ctx, "defaults", "read", plistPath, "CFBundleIdentifier"); err == nil {
			app.BundleID = strings.TrimSpace(res.Stdout)
		}
	}
	if app.Executable == "" {
		if res, err := r.Run(ctx, "defaults", "read", plistPath, "CFBundleExecutable"); err == nil {
			app.Executable = strings.TrimSpace(res.Stdout)
		}
	}

	if includeCodesign {
		if tid, err := QueryCodesignTeamID(ctx, r, clean); err == nil {
			app.TeamID = tid
		}
	}
	return app, nil
}

var skipRecurseBundleExts = map[string]bool{
	".bundle":      true,
	".framework":   true,
	".plugin":      true,
	".prefpane":    true,
	".qlgenerator": true,
	".saver":       true,
	".xpc":         true,
	".appex":       true,
}

// DiscoverApps enumerates `.app` bundles across searchDirs up to depth 5 without traversing symlinks or bundles.
func DiscoverApps(ctx context.Context, r Runner, searchDirs []string, includeCodesign bool) []AppBundle {
	const maxDepth = 5
	seen := make(map[string]bool)
	var out []AppBundle

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > maxDepth || ctx.Err() != nil {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			name := e.Name()
			if strings.HasPrefix(name, ".") || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			full := filepath.Clean(filepath.Join(dir, name))
			lowName := strings.ToLower(name)
			if strings.HasSuffix(lowName, ".app") {
				if !e.IsDir() {
					continue
				}
				if seen[full] {
					continue
				}
				seen[full] = true
				if app, err := InspectAppBundle(ctx, r, full, includeCodesign); err == nil {
					out = append(out, app)
				}
				// Never recurse inside an .app bundle.
				continue
			}
			if !e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(name))
			if skipRecurseBundleExts[ext] {
				continue
			}
			if depth < maxDepth {
				walk(full, depth+1)
			}
		}
	}

	for _, dir := range searchDirs {
		walk(dir, 1)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// QueryCodesignTeamID runs `codesign -dv <appPath>` and fails closed on errors/unexpected output.
// Genuinely unsigned bundles or `TeamIdentifier=not set` return ("", nil).
func QueryCodesignTeamID(ctx context.Context, r Runner, appPath string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	res, err := r.Run(ctx, "codesign", "-dv", appPath)
	// codesign -dv writes its metadata to stderr on macOS.
	combined := res.Stderr + "\n" + res.Stdout
	if strings.Contains(strings.ToLower(combined), "code object is not signed at all") {
		return "", nil
	}
	if strings.Contains(combined, "TeamIdentifier=") {
		return ParseCodesignTeamID(combined), nil
	}
	return "", fmt.Errorf("codesign query failed for %s: %v", appPath, err)
}

// ParseCodesignTeamID extracts `TeamIdentifier=...` from `codesign -dv` output.
func ParseCodesignTeamID(output string) string {
	for _, line := range strings.Split(output, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "TeamIdentifier=") {
			val := strings.TrimSpace(strings.TrimPrefix(t, "TeamIdentifier="))
			if val == "" || strings.EqualFold(val, "not set") {
				return ""
			}
			return val
		}
	}
	return ""
}

// QueryBrewCaskAppMap runs `brew info --cask --json=v2 --installed` and returns
// a map from lowercase `.app` basename (e.g. "cursor.app") to Homebrew Cask token.
func QueryBrewCaskAppMap(ctx context.Context, r Runner) (map[string]string, error) {
	if _, err := r.LookPath("brew"); err != nil {
		return map[string]string{}, nil
	}
	res, err := r.Run(ctx, "brew", "info", "--cask", "--json=v2", "--installed")
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return map[string]string{}, err
	}
	return ParseBrewCaskJSON([]byte(res.Stdout))
}

// ParseBrewCaskJSON parses `brew info --cask --json=v2 --installed` output into app->cask token pairs.
func ParseBrewCaskJSON(data []byte) (map[string]string, error) {
	var raw struct {
		Casks []struct {
			Token     string            `json:"token"`
			Artifacts []json.RawMessage `json:"artifacts"`
		} `json:"casks"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, cask := range raw.Casks {
		token := strings.TrimSpace(cask.Token)
		if token == "" {
			continue
		}
		for _, art := range cask.Artifacts {
			var obj map[string]json.RawMessage
			if json.Unmarshal(art, &obj) != nil {
				continue
			}
			appRaw, ok := obj["app"]
			if !ok {
				continue
			}
			var items []json.RawMessage
			if json.Unmarshal(appRaw, &items) != nil {
				continue
			}
			for _, it := range items {
				var s string
				if json.Unmarshal(it, &s) == nil && strings.HasSuffix(strings.ToLower(s), ".app") {
					out[strings.ToLower(filepath.Base(s))] = token
					continue
				}
				// Handle renamed app artifact objects like {"target": "Foo.app"}
				var rename struct {
					Target string `json:"target"`
				}
				if json.Unmarshal(it, &rename) == nil && strings.HasSuffix(strings.ToLower(rename.Target), ".app") {
					out[strings.ToLower(filepath.Base(rename.Target))] = token
				}
			}
		}
	}
	return out, nil
}

var genericPkgIDSegments = map[string]bool{
	"pkg":       true,
	"app":       true,
	"core":      true,
	"base":      true,
	"common":    true,
	"runtime":   true,
	"shared":    true,
	"resources": true,
	"install":   true,
	"installer": true,
	"support":   true,
	"daemon":    true,
	"agent":     true,
	"helper":    true,
}

var genericStructuralDirNames = map[string]bool{
	"bin":                   true,
	"sbin":                  true,
	"lib":                   true,
	"libexec":               true,
	"share":                 true,
	"include":               true,
	"etc":                   true,
	"var":                   true,
	"opt":                   true,
	"man":                   true,
	"doc":                   true,
	"audio":                 true,
	"plug-ins":              true,
	"components":            true,
	"vst":                   true,
	"vst3":                  true,
	"hal":                   true,
	"mas":                   true,
	"frameworks":            true,
	"extensions":            true,
	"developer":             true,
	"resources":             true,
	"plugins":               true,
	"helpers":               true,
	"privilegedhelpertools": true,
}

// QueryPkgReceipts finds macOS installer receipts matching bundleID and safely resolves leaf files and owned dirs.
func QueryPkgReceipts(ctx context.Context, r Runner, bundleID string, ownerTokens []string) ([]PkgReceipt, error) {
	bid := strings.TrimSpace(bundleID)
	if bid == "" {
		return nil, nil
	}
	res, err := r.Run(ctx, "pkgutil", "--pkgs")
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return nil, err
	}
	lowBID := strings.ToLower(bid)
	var matchedIDs []string
	for _, line := range strings.Split(res.Stdout, "\n") {
		pkg := strings.TrimSpace(line)
		if pkg == "" {
			continue
		}
		lowPkg := strings.ToLower(pkg)
		if lowPkg == lowBID || strings.HasPrefix(lowPkg, lowBID+".") {
			matchedIDs = append(matchedIDs, pkg)
		}
	}
	sort.Strings(matchedIDs)

	var receipts []PkgReceipt
	for _, id := range matchedIDs {
		rec := PkgReceipt{PackageID: id}
		if infoRes, ierr := r.Run(ctx, "pkgutil", "--pkg-info", id); ierr == nil {
			rec.Volume, rec.Location = ParsePkgInfo(infoRes.Stdout)
		}

		effectiveTokens := make([]string, 0, len(ownerTokens)+2)
		effectiveTokens = append(effectiveTokens, bid)
		effectiveTokens = append(effectiveTokens, ownerTokens...)
		parts := strings.Split(id, ".")
		if len(parts) > 0 {
			last := strings.TrimSpace(parts[len(parts)-1])
			if len(last) >= 4 && !genericPkgIDSegments[strings.ToLower(last)] {
				effectiveTokens = append(effectiveTokens, last)
			}
		}

		var files []string
		if filesRes, ferr := r.Run(ctx, "pkgutil", "--only-files", "--files", id); ferr == nil {
			files = ResolvePkgFiles(rec.Volume, rec.Location, filesRes.Stdout)
		}
		var ownedDirs []string
		if dirsRes, derr := r.Run(ctx, "pkgutil", "--only-dirs", "--files", id); derr == nil {
			rawDirs := ResolvePkgFiles(rec.Volume, rec.Location, dirsRes.Stdout)
			ownedDirs = FilterOwnedPkgDirs(rawDirs, effectiveTokens)
		}

		// Remove from rec.Files any file that lies inside an already-kept rec.Dirs entry.
		if len(ownedDirs) > 0 && len(files) > 0 {
			filtered := make([]string, 0, len(files))
			for _, f := range files {
				cf := filepath.Clean(f)
				covered := false
				for _, d := range ownedDirs {
					if cf == d || strings.HasPrefix(cf, d+string(os.PathSeparator)) {
						covered = true
						break
					}
				}
				if !covered {
					filtered = append(filtered, cf)
				}
			}
			files = filtered
		}
		rec.Dirs = ownedDirs
		rec.Files = files
		receipts = append(receipts, rec)
	}
	return receipts, nil
}

// FilterOwnedPkgDirs retains only top-most non-structural directories at depth >= 3 matching ownerTokens.
func FilterOwnedPkgDirs(dirs []string, ownerTokens []string) []string {
	var candidates []string
	seen := make(map[string]bool)
	for _, raw := range dirs {
		d := filepath.Clean(raw)
		if d == "" || d == "/" || seen[d] {
			continue
		}
		segs := splitAbsSegments(d)
		if len(segs) < 3 {
			continue
		}
		baseLow := strings.ToLower(filepath.Base(d))
		if genericStructuralDirNames[baseLow] {
			continue
		}
		if !dirBaseMatchesOwner(baseLow, ownerTokens) {
			continue
		}
		seen[d] = true
		candidates = append(candidates, d)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if len(candidates[i]) != len(candidates[j]) {
			return len(candidates[i]) < len(candidates[j])
		}
		return candidates[i] < candidates[j]
	})

	var kept []string
	for _, c := range candidates {
		nested := false
		for _, k := range kept {
			if c == k || strings.HasPrefix(c, k+string(os.PathSeparator)) {
				nested = true
				break
			}
		}
		if !nested {
			kept = append(kept, c)
		}
	}
	sort.Strings(kept)
	return kept
}

func splitAbsSegments(p string) []string {
	parts := strings.Split(filepath.Clean(p), string(os.PathSeparator))
	var out []string
	for _, s := range parts {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func dirBaseMatchesOwner(baseLow string, ownerTokens []string) bool {
	if baseLow == "" {
		return false
	}
	baseSegs := strings.FieldsFunc(baseLow, func(r rune) bool {
		return r == '.' || r == '-' || r == '_' || r == ' '
	})
	for _, raw := range ownerTokens {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if len(tok) < 3 {
			continue
		}
		if baseLow == tok || strings.HasPrefix(baseLow, tok+".") {
			return true
		}
		for _, seg := range baseSegs {
			if seg == tok {
				return true
			}
		}
	}
	return false
}

// ParsePkgInfo extracts volume and location fields from `pkgutil --pkg-info <id>`.
func ParsePkgInfo(stdout string) (volume string, location string) {
	for _, line := range strings.Split(stdout, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "volume":
			volume = strings.TrimSpace(v)
		case "location":
			location = strings.TrimSpace(v)
		}
	}
	if volume == "" {
		volume = "/"
	}
	return volume, location
}

// ResolvePkgFiles joins pkgutil volume + location + relative file lines into absolute cleaned paths.
func ResolvePkgFiles(volume, location, filesStdout string) []string {
	base := volume
	if base == "" {
		base = "/"
	}
	if strings.TrimSpace(location) != "" && location != "(null)" {
		base = filepath.Join(base, location)
	}
	var out []string
	for _, line := range strings.Split(filesStdout, "\n") {
		rel := strings.TrimSpace(line)
		if rel == "" || rel == "." {
			continue
		}
		out = append(out, filepath.Clean(filepath.Join(base, rel)))
	}
	return out
}

// ReadLaunchdLabel extracts the `Label` key from a LaunchAgent/LaunchDaemon plist.
func ReadLaunchdLabel(ctx context.Context, r Runner, plistPath string) string {
	if data, err := ReadPlistJSON(ctx, r, plistPath); err == nil {
		var m struct {
			Label string `json:"Label"`
		}
		if json.Unmarshal(data, &m) == nil && strings.TrimSpace(m.Label) != "" {
			return strings.TrimSpace(m.Label)
		}
	}
	if res, err := r.Run(ctx, "defaults", "read", plistPath, "Label"); err == nil {
		return strings.TrimSpace(res.Stdout)
	}
	return strings.TrimSuffix(filepath.Base(plistPath), ".plist")
}

// FormatLaunchctlDomain returns the current user's GUI launchctl domain (`gui/<uid>`).
func FormatLaunchctlDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}
