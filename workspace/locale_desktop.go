package workspace

import "strings"

// DisplayMarker is local to the simulator. Its previews are never applied
// to files, a running desktop or a service manager.
const DisplayMarker = ManagedMarker

func localeEnvironment(s LocaleSummary) string {
	lines := []string{DisplayMarker, "TZ=" + s.Timezone, "LANG=" + s.Locale}
	if !strings.HasPrefix(s.Locale, "C") {
		tag, _, _ := strings.Cut(s.Locale, ".")
		lang, _, _ := strings.Cut(tag, "_")
		lines = append(lines, "LANGUAGE="+tag+":"+lang)
	}
	return strings.Join(append(lines, "WS_SCREEN="+s.Screen), "\n") + "\n"
}

// DesktopScreen uses the desktop's fallback for a missing or damaged input.
// An explicit configuration request, in contrast, rejects an invalid screen.
func DesktopScreen(screen string) string {
	if !validScreen(screen) {
		return defaultLocale().Screen
	}
	return screen
}

// Packages uses the same synthetic three-column records as CheckHostPackages.
type DesktopObservation struct {
	Packages           string `json:"packages"`
	TranslationRegular bool   `json:"translationRegular"`
	HasZH              bool   `json:"hasZH"`
	HasZHCN            bool   `json:"hasZHCN"`
}

func (o DesktopObservation) useTranslation() bool {
	return o.TranslationRegular && o.HasZH && !o.HasZHCN
}

type LocaleRegion struct {
	Timezone string `json:"timezone"`
	Locale   string `json:"locale"`
}

type DesktopLocale struct {
	Environment    string       `json:"environment"`
	Region         LocaleRegion `json:"region"`
	Screen         string       `json:"screen"`
	Depth          int          `json:"depth"`
	Resizable      bool         `json:"resizable"`
	UseTranslation bool         `json:"useTranslation"`
	MissingFonts   []string     `json:"missingFonts"`
}

func (m *Manager) DesktopLocale(id string, o DesktopObservation) (DesktopLocale, error) {
	m.mu.RLock()
	u := m.records[id]
	if u == nil {
		m.mu.RUnlock()
		return DesktopLocale{}, ErrNotFound
	}
	state := u.locale
	m.mu.RUnlock()
	s := state.summary()
	d := DesktopLocale{
		Environment: state.environment, Region: LocaleRegion{s.Timezone, s.Locale},
		Screen: DesktopScreen(s.Screen), Depth: 24, UseTranslation: o.useTranslation(),
		MissingFonts: []string{},
	}
	have := installedPackages(o.Packages)
	for _, font := range HostPackageNames("") {
		if !strings.HasPrefix(font, "fonts-") && !strings.HasPrefix(font, "xfonts-") {
			continue
		}
		if _, ok := have[font]; !ok {
			d.MissingFonts = append(d.MissingFonts, font)
		}
	}
	return d, nil
}

// RenderDesktopLanguage handles the final display-language placeholder in
// an otherwise resolved preview. Both possible substitutions are comments.
func RenderDesktopLanguage(template string, o DesktopObservation) (string, error) {
	if !managedTemplateOK(template) {
		return "", ErrInvalid
	}
	return finishManagedPreview(strings.ReplaceAll(template, "NOVNCLOCALE", languagePreview(o)))
}
