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
		app.TeamID = QueryCodesignTeamID(ctx, r, clean)
	}
	return app, nil
}

// DiscoverApps enumerates `.app` bundles across searchDirs without traversing symlinks.
func DiscoverApps(ctx context.Context, r Runner, searchDirs []string, includeCodesign bool) []AppBundle {
	seen := make(map[string]bool)
	var out []AppBundle
	for _, dir := range searchDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasSuffix(name, ".app") || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			full := filepath.Clean(filepath.Join(dir, name))
			if seen[full] {
				continue
			}
			seen[full] = true
			if app, err := InspectAppBundle(ctx, r, full, includeCodesign); err == nil {
				out = append(out, app)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// QueryCodesignTeamID runs `codesign -dv <appPath>` and parses the TeamIdentifier line.
func QueryCodesignTeamID(ctx context.Context, r Runner, appPath string) string {
	res, _ := r.Run(ctx, "codesign", "-dv", appPath)
	// codesign -dv writes its metadata to stderr on macOS.
	return ParseCodesignTeamID(res.Stderr + "\n" + res.Stdout)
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

// QueryPkgReceipts finds macOS installer receipts matching bundleID and resolves their installed file paths.
func QueryPkgReceipts(ctx context.Context, r Runner, bundleID string) ([]PkgReceipt, error) {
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
		if filesRes, ferr := r.Run(ctx, "pkgutil", "--files", id); ferr == nil {
			rec.Files = ResolvePkgFiles(rec.Volume, rec.Location, filesRes.Stdout)
		}
		receipts = append(receipts, rec)
	}
	return receipts, nil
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
