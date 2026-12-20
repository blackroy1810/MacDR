package uninstall

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"macdr/internal/macos"
)

var byHostUUIDSuffixRe = regexp.MustCompile(`\.[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// OwnershipIndex resolves longest-bundle-ID-prefix ownership collisions across installed apps.
type OwnershipIndex struct {
	apps []macos.AppBundle
}

// NewOwnershipIndex constructs an OwnershipIndex from discovered installed applications.
func NewOwnershipIndex(apps []macos.AppBundle) OwnershipIndex {
	cp := make([]macos.AppBundle, len(apps))
	copy(cp, apps)
	return OwnershipIndex{apps: cp}
}

// ClaimedByOtherApp reports whether candidateName belongs to a different installed app
// via longest-BundleID-prefix match or exact BundleID/Name match.
func (idx OwnershipIndex) ClaimedByOtherApp(candidateName string, target macos.AppBundle) (string, bool) {
	stem := normalizeCandidateName(candidateName)
	if stem == "" {
		return "", false
	}
	targetPath := filepath.Clean(target.Path)
	targetBID := strings.ToLower(strings.TrimSpace(target.BundleID))

	bestLen := -1
	bestName := ""
	for _, other := range idx.apps {
		if filepath.Clean(other.Path) == targetPath {
			continue
		}
		otherBID := strings.ToLower(strings.TrimSpace(other.BundleID))
		otherName := strings.ToLower(strings.TrimSpace(other.Name))

		// Longest-BundleID-prefix wins (e.g. com.google.Chrome.canary beats com.google.Chrome).
		if otherBID != "" && len(otherBID) > len(targetBID) {
			if stem == otherBID || strings.HasPrefix(stem, otherBID+".") || strings.HasPrefix(stem, otherBID+"-") {
				if len(otherBID) > bestLen {
					bestLen = len(otherBID)
					bestName = other.Name
				}
				continue
			}
		}

		// Exact match against another app's distinct BundleID or Name.
		if otherBID != "" && otherBID != targetBID {
			if stem == otherBID || (otherName != "" && stem == otherName) {
				if len(otherBID) > bestLen {
					bestLen = len(otherBID)
					bestName = other.Name
				}
			}
		}
	}
	if bestLen >= 0 {
		return bestName, true
	}
	return "", false
}

// IsInsideOtherAppBundle reports whether candidatePath equals or lies inside another installed app bundle.
func (idx OwnershipIndex) IsInsideOtherAppBundle(candidatePath string, target macos.AppBundle) bool {
	clean := filepath.Clean(candidatePath)
	targetPath := filepath.Clean(target.Path)
	for _, other := range idx.apps {
		otherPath := filepath.Clean(other.Path)
		if otherPath == targetPath {
			continue
		}
		if clean == otherPath || isSubpath(clean, otherPath) {
			return true
		}
	}
	return false
}

func normalizeCandidateName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	for _, ext := range []string{".plist", ".savedstate", ".binarycookies"} {
		if strings.HasSuffix(s, ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	s = byHostUUIDSuffixRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func buildOwnerTokens(app macos.AppBundle) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		t := strings.TrimSpace(raw)
		if t == "" {
			return
		}
		k := strings.ToLower(t)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, t)
	}
	add(app.BundleID)
	add(app.Name)
	add(strings.TrimSuffix(filepath.Base(app.Path), ".app"))
	add(app.Executable)
	return out
}

func matchLaunchdPlists(dir, bundleID string, target macos.AppBundle, idx OwnershipIndex) []string {
	bid := strings.ToLower(strings.TrimSpace(bundleID))
	if bid == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".plist") {
			continue
		}
		stem := name[:len(name)-len(".plist")]
		lowStem := strings.ToLower(stem)
		if lowStem != bid && !strings.HasPrefix(lowStem, bid+".") && !strings.HasPrefix(lowStem, bid+"-") {
			continue
		}
		if _, claimed := idx.ClaimedByOtherApp(stem, target); claimed {
			continue
		}
		out = append(out, filepath.Join(dir, name))
	}
	sort.Strings(out)
	return out
}

func matchesSharedBinName(filePath string, target macos.AppBundle) bool {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(filePath)))
	if base == "" {
		return false
	}
	appBase := strings.ToLower(strings.TrimSuffix(filepath.Base(target.Path), ".app"))
	for _, cand := range []string{target.Executable, target.Name, appBase} {
		c := strings.ToLower(strings.TrimSpace(cand))
		if c != "" && base == c {
			return true
		}
	}
	return false
}
