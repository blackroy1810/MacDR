package uninstall

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"macdr/internal/config"
	"macdr/internal/macos"
	"macdr/internal/safety"
)

var (
	uuidDirRe        = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	reverseDNSStemRe = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9_-]+){2,}$`)
)

var builtinSkipExact = map[string]bool{
	"mobilemeaccounts":                         true,
	"loginwindow":                              true,
	"pbs":                                      true,
	"systempreferences":                        true,
	"globalpreferences":                        true,
	"byhost":                                   true,
	"icloudmailagent":                          true,
	"cloudkit":                                 true,
	"familycircled":                            true,
	"familycircle":                             true,
	"familysettings":                           true,
	"askpermissiond":                           true,
	"askpermission":                            true,
	"gamekit":                                  true,
	"audiounitcache":                           true,
	"amsdatamigratortool":                      true,
	"diagnostics_agent":                        true,
	"mbuseragent":                              true,
	"sharedfilelistd":                          true,
	"appplaceholdersyncd":                      true,
	"contactsd":                                true,
	"homeenergyd":                              true,
	"ilifemediabrowser":                        true,
	"identityservicesd":                        true,
	"locationaccessstored":                     true,
	"privatecloudcomputed":                     true,
	"stickersd":                                true,
	"summary-events":                           true,
	"tipsd":                                    true,
	"proapps":                                  true,
	"motion":                                   true,
	"org.cups.printingprefs":                   true,
	"org.sparkle-project.sparkle.autoupdate":   true,
	"pipx":                                     true,
	"py-yfinance":                              true,
	"cctclearcutlogger":                        true,
	"phtphenotype":                             true,
	"gippseudonymousid":                        true,
	"databases":                                true,
	"webpush":                                  true,
	"websitedata":                              true,
}

type orphanScanDir struct {
	rel            string
	mode           safety.DeleteMode
	stripExt       string
	plistOnly      bool
	reverseDNSExts []string
}

var orphanScanDirs = []orphanScanDir{
	{rel: "Application Support", mode: safety.ModeTrash},
	{rel: "Caches", mode: safety.ModeTrash},
	{rel: "Containers", mode: safety.ModeTrash},
	{rel: "Preferences", mode: safety.ModeTrash, stripExt: ".plist", plistOnly: true, reverseDNSExts: []string{".license", ".sha256"}},
	{rel: "Saved Application State", mode: safety.ModeTrash, stripExt: ".savedState"},
	{rel: "HTTPStorages", mode: safety.ModeTrash, stripExt: ".binarycookies"},
	{rel: "WebKit", mode: safety.ModeTrash},
}

type appIndex struct {
	exact   map[string]bool
	compact map[string]bool
	vendors map[string]bool
	ignores map[string]bool
}

var genericVendorTokens = map[string]bool{
	"com": true, "org": true, "net": true, "io": true, "app": true,
	"dev": true, "web": true, "mac": true, "macos": true, "osx": true,
	"local": true, "github": true, "gitlab": true, "todesktop": true,
	"electron": true, "googlecode": true, "sourceforge": true, "bitbucket": true,
	"software": true, "studio": true, "labs": true, "cloud": true, "system": true,
	"client": true, "helper": true, "tools": true, "utils": true, "utility": true,
	"utilities": true, "install": true, "uninstall": true, "setup": true,
	"update": true, "updater": true, "open": true, "free": true, "easy": true,
	"fast": true, "smart": true, "mini": true, "lite": true, "auto": true,
	"super": true, "quick": true, "simple": true, "clean": true, "code": true,
	"visual": true, "remote": true, "desktop": true, "music": true, "video": true,
	"photo": true, "audio": true, "file": true, "disk": true, "home": true,
	"work": true, "office": true, "global": true, "public": true, "private": true,
	"shared": true, "common": true, "core": true, "base": true, "main": true,
	"test": true, "demo": true, "python": true, "the": true, "my": true, "new": true,
}

var helperSuffixes = []string{
	"crashreporter",
	"autoupdater",
	"autoupdate",
	"updateclient",
	"crashpad",
	"launcher",
	"companion",
	"services",
	"updater",
	"service",
	"update",
	"helper",
	"client",
	"daemon",
	"broker",
	"shipit",
	"agent",
	"sync",
}

func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

func stripHelperSuffixes(comp string) string {
	cur := comp
	for pass := 0; pass < 2; pass++ {
		trimmed := false
		for _, suf := range helperSuffixes {
			if strings.HasSuffix(cur, suf) && len(cur)-len(suf) >= 4 {
				cur = cur[:len(cur)-len(suf)]
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	return cur
}

func buildAppIndex(apps []macos.AppBundle, ignoreNames []string) appIndex {
	mergedIgnores := make([]string, 0, len(ignoreNames)+len(config.BuiltinProtectedOrphanNames()))
	mergedIgnores = append(mergedIgnores, config.BuiltinProtectedOrphanNames()...)
	mergedIgnores = append(mergedIgnores, ignoreNames...)
	idx := appIndex{
		exact:   make(map[string]bool),
		compact: make(map[string]bool),
		vendors: make(map[string]bool),
		ignores: buildIgnoreSet(mergedIgnores),
	}

	addToken := func(raw string) {
		low := strings.ToLower(strings.TrimSpace(raw))
		if low == "" {
			return
		}
		idx.exact[low] = true
		comp := compactToken(low)
		if len(comp) >= 3 {
			idx.compact[comp] = true
		}
	}

	addVendorFromName := func(raw string) {
		fields := strings.Fields(raw)
		if len(fields) < 2 {
			return
		}
		first := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(first) >= 4 && !genericVendorTokens[first] && hasLetter(first) {
			idx.vendors[first] = true
		}
	}

	for _, a := range apps {
		base := strings.TrimSuffix(filepath.Base(a.Path), ".app")
		addToken(a.Name)
		addToken(base)
		addToken(a.Executable)
		addVendorFromName(a.Name)
		addVendorFromName(base)
		if bid := strings.ToLower(strings.TrimSpace(a.BundleID)); bid != "" {
			addToken(bid)
			parts := strings.Split(bid, ".")
			if len(parts) >= 2 {
				idx.vendors[parts[0]+"."+parts[1]] = true
				if len(parts[1]) >= 3 && !genericVendorTokens[parts[1]] {
					idx.vendors[parts[1]] = true
				}
			}
			if len(parts) >= 3 {
				last := parts[len(parts)-1]
				if len(last) >= 4 {
					addToken(last)
				}
			}
		}
	}
	return idx
}

func (idx appIndex) shouldSkip(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" || strings.HasPrefix(low, ".") {
		return true
	}
	if strings.HasPrefix(low, "com.apple.") ||
		strings.HasPrefix(low, "group.com.apple.") ||
		strings.HasPrefix(low, "apple.") ||
		strings.HasPrefix(low, "aaprofilepicture_") ||
		strings.HasPrefix(low, "default.store") {
		return true
	}
	if uuidDirRe.MatchString(low) {
		return true
	}
	if builtinSkipExact[low] {
		return true
	}
	if idx.ignores[low] || idx.exact[low] || idx.vendors[low] {
		return true
	}
	// Skip hyphen-suffixed helper caches belonging to installed apps or ignored dev tools
	// (e.g., cursor-compile-cache, claude-cli-nodejs, conda-anaconda-tos).
	if head, _, hasDash := strings.Cut(low, "-"); hasDash && len(head) >= 4 {
		if idx.exact[head] || idx.ignores[head] {
			return true
		}
	}
	comp := compactToken(low)
	if len(comp) >= 3 && idx.compact[comp] {
		return true
	}
	if stripped := stripHelperSuffixes(comp); stripped != comp && len(stripped) >= 4 {
		if idx.exact[stripped] || idx.compact[stripped] || idx.vendors[stripped] || idx.ignores[stripped] {
			return true
		}
	}

	// Reverse-DNS vendor/prefix check against ignore list and installed app vendors.
	if strings.Contains(low, ".") {
		parts := strings.Split(low, ".")
		if len(parts) >= 2 {
			prefix := parts[0] + "." + parts[1]
			if idx.vendors[prefix] || idx.vendors[parts[1]] || idx.ignores[parts[1]] ||
				(len(parts[1]) >= 4 && !genericVendorTokens[parts[1]] && idx.exact[parts[1]]) {
				return true
			}
		}
		last := compactToken(parts[len(parts)-1])
		if stripped := stripHelperSuffixes(last); stripped != last && len(stripped) >= 4 {
			if idx.exact[stripped] || idx.compact[stripped] {
				return true
			}
		}
		for _, p := range parts {
			if len(p) >= 3 && idx.ignores[p] {
				return true
			}
		}
	}
	return false
}

// ScanOrphans scans ~/Library residual directories for orphaned entries that do not match
// any installed app (user or system) and are not in OrphanIgnoreNames or Apple prefixes.
func ScanOrphans(ctx context.Context, opts Options) OrphanReport {
	o := opts.withDefaults()
	searchDirs := make([]string, 0, len(o.AppDirs)+len(o.SystemAppDirs)+len(o.InputMethodDirs))
	searchDirs = append(searchDirs, o.AppDirs...)
	searchDirs = append(searchDirs, o.SystemAppDirs...)
	searchDirs = append(searchDirs, o.InputMethodDirs...)
	apps := macos.DiscoverApps(ctx, o.Runner, searchDirs, false)
	idx := buildAppIndex(apps, o.Config.OrphanIgnoreNames)

	userLib := filepath.Join(o.HomeDir, "Library")
	var orphans []Artifact
	for _, spec := range orphanScanDirs {
		dir := filepath.Join(userLib, spec.rel)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			rawName := e.Name()
			if strings.HasPrefix(rawName, ".") {
				continue
			}
			lowRaw := strings.ToLower(rawName)
			token := rawName
			if spec.plistOnly {
				switch {
				case strings.HasSuffix(lowRaw, ".plist"):
					token = rawName[:len(rawName)-len(".plist")]
				default:
					matched := false
					if !e.IsDir() {
						for _, ext := range spec.reverseDNSExts {
							if strings.HasSuffix(lowRaw, strings.ToLower(ext)) {
								stem := rawName[:len(rawName)-len(ext)]
								if reverseDNSStemRe.MatchString(strings.ToLower(stem)) {
									token = stem
									matched = true
								}
								break
							}
						}
					}
					if !matched {
						continue
					}
				}
			} else if spec.stripExt != "" && strings.HasSuffix(lowRaw, strings.ToLower(spec.stripExt)) {
				token = rawName[:len(rawName)-len(spec.stripExt)]
			}
			if idx.shouldSkip(rawName) || idx.shouldSkip(token) {
				continue
			}
			orphans = append(orphans, Artifact{
				Path:     filepath.Clean(filepath.Join(dir, rawName)),
				Kind:     "orphan",
				Domain:   "user",
				Mode:     spec.mode,
				Selected: false, // user must explicitly opt in
				Reason:   "no matching installed app in " + spec.rel,
			})
		}
	}

	measureArtifacts(ctx, orphans)
	sort.Slice(orphans, func(i, j int) bool {
		if orphans[i].Bytes != orphans[j].Bytes {
			return orphans[i].Bytes > orphans[j].Bytes
		}
		return orphans[i].Path < orphans[j].Path
	})

	var total uint64
	for _, art := range orphans {
		total += art.Bytes
	}
	return OrphanReport{
		ScannedApps: len(apps),
		Orphans:     orphans,
		TotalBytes:  total,
	}
}

// ExecuteOrphans removes selected orphans through safety.Gate respecting DryRun and Purge.
func ExecuteOrphans(_ context.Context, opts Options, report OrphanReport, selectedPaths map[string]bool) OrphanReport {
	o := opts.withDefaults()
	effectiveDryRun := o.DryRun || (o.Gate != nil && o.Gate.DryRun)
	gate := o.makeGate(effectiveDryRun, nil)

	out := report
	out.Mutations = nil
	out.TotalReclaimedBytes = 0

	for _, art := range report.Orphans {
		if selectedPaths != nil {
			if !selectedPaths[art.Path] {
				continue
			}
		} else if !art.Selected {
			continue
		}
		res := gate.Execute(safety.MutationItem{
			Path:     art.Path,
			Mode:     effectiveMode(art.Mode, o.Purge),
			Category: "orphan",
			Reason:   art.Reason,
		})
		out.Mutations = append(out.Mutations, res)
		if res.Status == safety.ActionDeleted || res.Status == safety.ActionTrashed || res.Status == safety.ActionDryRun {
			out.TotalReclaimedBytes += res.Bytes
		}
	}
	return out
}

func compactToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case ' ', '-', '_', '.':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
