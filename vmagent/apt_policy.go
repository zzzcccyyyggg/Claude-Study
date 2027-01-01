package vmagent

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// APTPolicyRuntimeDir is the Linux guest path in the toolchain's aptManager.
// The offline writer always receives a separate, already-open backing root.
const APTPolicyRuntimeDir = "/run/wscompute"

const aptPolicyPrefix = "apt-policy-"

// The two deb822 stanzas are one 308-byte literal, including the final LF.
const aptDebianSources = `Types: deb
URIs: https://deb.debian.org/debian
Suites: trixie trixie-updates
Components: main
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg

Types: deb
URIs: https://deb.debian.org/debian-security
Suites: trixie-security
Components: main
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg
`

// APTPolicy describes a single guest transaction. All paths are in the
// guest namespace, including when rendering or testing on Windows.
type APTPolicy struct {
	Directory   string
	ConfigPath  string
	SourcesPath string
	EmptyDir    string
	Config      string
	Sources     string
	Env         []string
}

// RenderAPTPolicy reproduces aptManager.policy for an already chosen guest
// directory. It reads no files or process environment and launches no tools.
func RenderAPTPolicy(dir string) (APTPolicy, error) {
	suffix, ok := strings.CutPrefix(path.Base(dir), aptPolicyPrefix)
	if !ok || suffix == "" || !path.IsAbs(dir) || path.Clean(dir) != dir ||
		!utf8.ValidString(dir) || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
		return APTPolicy{}, errors.New("invalid guest APT policy directory")
	}
	p := APTPolicy{
		Directory:   dir,
		ConfigPath:  path.Join(dir, "apt.conf"),
		SourcesPath: path.Join(dir, "debian.sources"),
		EmptyDir:    path.Join(dir, "empty"),
		Sources:     aptDebianSources,
	}
	var config strings.Builder
	config.WriteString(BuildToolProxyFiles().APTConfig)
	fmt.Fprintf(&config, "Dir::Etc::sourcelist %q;\n", p.SourcesPath)
	for _, key := range []string{"parts", "sourceparts", "preferencesparts"} {
		fmt.Fprintf(&config, "Dir::Etc::%s %q;\n", key, p.EmptyDir)
	}
	p.Config = config.String()
	p.Env = []string{
		"APT_CONFIG=" + p.ConfigPath,
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/root",
		"LC_ALL=C",
		"DEBIAN_FRONTEND=noninteractive",
	}
	return p, nil
}
