package workspace

import (
	"slices"
	"strings"
)

// HostPackageRequest is a synthetic snapshot. Installed contains one
// tab-separated name, version and abbreviated status record per line.
type HostPackageRequest struct {
	Version     string   `json:"version"`
	Installed   string   `json:"installed"`
	ChromeFiles []string `json:"chromeFiles"`
}

type HostPackagePlan struct {
	PackagesMissing []string `json:"packagesMissing"`
	VersionProblems []string `json:"versionProblems"`
	ChromeDeb       bool     `json:"chromeDeb"`
	Ready           bool     `json:"ready"`
	PrepareXRDP     bool     `json:"prepareXRDP"`
	NeedChrome      bool     `json:"needChrome"`
}

// HostPackageNames returns the ordered union of shared desktop packages
// and browser dependencies. Unknown releases use baseline package names.
func HostPackageNames(version string) []string {
	desktop := strings.Fields(`
        xfce4 xfce4-terminal dbus-x11 xrdp tigervnc-standalone-server
        tigervnc-tools xfonts-base fonts-noto-cjk xdg-utils acl novnc websockify
        fcitx5 fcitx5-pinyin fcitx5-frontend-gtk3 fcitx5-frontend-qt5 fcitx5-config-qt
        python3-pip mousepad python3-yaml`)
	libraries := strings.Fields(`
        ca-certificates fonts-liberation libasound2 libatk-bridge2.0-0 libatk1.0-0
        libatspi2.0-0 libcairo2 libcups2 libcurl4 libdbus-1-3 libexpat1 libgbm1
        libglib2.0-0 libgtk-3-0 libnspr4 libnss3 libpango-1.0-0 libudev1 libvulkan1
        libx11-6 libxcb1 libxcomposite1 libxdamage1 libxext6 libxfixes3
        libxkbcommon0 libxrandr2 wget xdg-utils`)
	for _, lib := range libraries {
		if version == "24.04" || version == "26.04" {
			switch lib {
			case "libasound2", "libatk-bridge2.0-0", "libatk1.0-0", "libatspi2.0-0", "libcups2", "libcurl4", "libglib2.0-0", "libgtk-3-0":
				lib += "t64"
			}
		}
		if !slices.Contains(desktop, lib) {
			desktop = append(desktop, lib)
		}
	}
	return desktop
}

func installedPackages(text string) map[string]string {
	found := make(map[string]string)
	lines := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			return true
		}
		return false
	})
	for _, line := range lines {
		cols := strings.Split(line, "\t")
		if len(cols) == 3 && strings.HasPrefix(strings.TrimSpace(cols[2]), "ii") {
			found[cols[0]] = cols[1]
		}
	}
	return found
}

// CheckHostPackages only computes missing prerequisites. A version
// discrepancy is reported separately and never schedules a replacement.
func CheckHostPackages(q HostPackageRequest) HostPackagePlan {
	p := HostPackagePlan{PackagesMissing: []string{}, VersionProblems: []string{}}
	installed := installedPackages(q.Installed)
	for _, name := range HostPackageNames(q.Version) {
		if _, ok := installed[name]; !ok {
			p.PackagesMissing = append(p.PackagesMissing, name)
		}
	}
	prefixes := [3]string{"4.16", "0.9.17", "1.12."}
	switch q.Version {
	case "24.04":
		prefixes = [3]string{"4.18", "0.9.24", "1.13."}
	case "26.04":
		prefixes = [3]string{"4.20", "0.10.", "1.15."}
	}
	for i, name := range [...]string{"xfce4", "xrdp", "tigervnc-standalone-server"} {
		if version, ok := installed[name]; ok && !strings.HasPrefix(version, prefixes[i]) {
			p.VersionProblems = append(p.VersionProblems, name)
		}
	}
	for _, name := range q.ChromeFiles {
		if strings.HasPrefix(name, "google-chrome-stable_") && strings.HasSuffix(name, "_amd64.deb") {
			p.ChromeDeb = true
			break
		}
	}
	p.Ready = len(p.PackagesMissing) == 0 && p.ChromeDeb
	p.PrepareXRDP = slices.Contains(p.PackagesMissing, "xrdp")
	p.NeedChrome = !p.ChromeDeb
	return p
}
