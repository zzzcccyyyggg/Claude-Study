package workspace

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrLocaleIO     = errors.New("区域设置观测或保存失败")
	zonePattern     = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,40}(/[A-Za-z0-9_+-]{1,40}){0,2}$`)
	languagePattern = regexp.MustCompile(`^[A-Za-z]{1,8}(_[A-Z]{2})?(\.[A-Za-z0-9-]{1,16})?$`)
	screenPattern   = regexp.MustCompile(`^([1-9][0-9]{2,3})x([1-9][0-9]{2,3})$`)
)

// LocaleSummary is the public, display-only subset of a workspace's settings.
type LocaleSummary struct {
	Configured bool   `json:"configured"`
	Timezone   string `json:"timezone"`
	Locale     string `json:"locale"`
	Screen     string `json:"screen"`
}

type LocaleResult struct {
	ID       string        `json:"id"`
	Identity LocaleSummary `json:"identity"`
}

// LocaleObservation replaces host probes and both stages of the write.
// A nil inventory selects the bundled fixture, an empty slice means none.
type LocaleObservation struct {
	Timezones    []string `json:"timezones"`
	Locales      []string `json:"locales"`
	ProbeFailed  bool     `json:"probeFailed"`
	WriteFailed  bool     `json:"writeFailed"`
	CommitFailed bool     `json:"commitFailed"`
}

type localeState struct {
	current     LocaleSummary
	environment string
}

func defaultLocale() LocaleSummary {
	return LocaleSummary{Timezone: "America/Los_Angeles", Locale: "C.UTF-8", Screen: "1600x900"}
}

func (s localeState) summary() LocaleSummary {
	if !s.current.Configured {
		return defaultLocale()
	}
	return s.current
}

func validScreen(v string) bool {
	m := screenPattern.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	w, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	return w >= 800 && w <= 3840 && h >= 600 && h <= 2160
}

func validZone(v string) bool {
	switch v {
	case "leapseconds", "posixrules", "tzdata", "iso3166", "zone", "zone1970":
		return false
	}
	return zonePattern.MatchString(v)
}

// Only the codeset, not the language or territory, is normalized.
func localeKey(v string) string {
	base, code, ok := strings.Cut(v, ".")
	if !ok {
		return base
	}
	return base + "." + strings.ReplaceAll(strings.ToLower(code), "-", "")
}

func parseLocale(raw []byte) (LocaleSummary, error) {
	var v LocaleSummary
	if len(raw) > 512 {
		return v, ErrInvalid
	}
	keys, e := requestFields(raw, map[string]any{"timezone": &v.Timezone, "locale": &v.Locale, "screen": &v.Screen})
	if e != nil || keys["timezone"] && !validZone(v.Timezone) ||
		keys["locale"] && !languagePattern.MatchString(v.Locale) ||
		keys["screen"] && !validScreen(v.Screen) {
		return LocaleSummary{}, ErrInvalid
	}
	return v, nil
}

// ValidateLocaleJSON checks syntax only. Availability depends on observations.
func ValidateLocaleJSON(raw []byte) bool {
	_, err := parseLocale(raw)
	return err == nil
}

func (o LocaleObservation) check(v LocaleSummary) error {
	if v.Timezone != "" {
		if o.Timezones == nil {
			o.Timezones = []string{"UTC", "Etc/UTC", "America/Los_Angeles", "America/New_York", "Asia/Shanghai", "Asia/Tokyo", "Europe/London"}
		}
		if !slices.Contains(o.Timezones, v.Timezone) {
			return ErrInvalid
		}
	}
	if v.Locale == "" || v.Locale == defaultLocale().Locale {
		return nil
	}
	if o.ProbeFailed {
		return ErrLocaleIO
	}
	if o.Locales == nil {
		o.Locales = []string{"C", "C.utf8", "POSIX", "en_US.utf8", "en_GB.utf8", "zh_CN.utf8", "ja_JP.utf8"}
	}
	want := localeKey(v.Locale)
	for _, item := range o.Locales {
		if localeKey(strings.TrimSpace(item)) == want {
			return nil
		}
	}
	return ErrInvalid
}

func (m *Manager) LocaleStatus(id string) (LocaleResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return LocaleResult{}, ErrNotFound
	}
	return LocaleResult{id, u.locale.summary()}, nil
}

func (m *Manager) SetLocaleJSON(id string, raw []byte, obs ...LocaleObservation) (LocaleResult, error) {
	q, e := parseLocale(raw)
	if e != nil {
		return LocaleResult{}, e
	}
	return m.updateLocale(id, &q, obs)
}

func (m *Manager) ClearLocale(id string, obs ...LocaleObservation) (LocaleResult, error) {
	return m.updateLocale(id, nil, obs)
}

func (m *Manager) updateLocale(id string, patch *LocaleSummary, observations []LocaleObservation) (LocaleResult, error) {
	var o LocaleObservation
	switch len(observations) {
	case 0:
	case 1:
		o = observations[0]
	default:
		return LocaleResult{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return LocaleResult{}, ErrNotFound
	}
	if u.State != "stopped" && u.State != "failed" {
		return LocaleResult{}, ErrState
	}

	// Stage the rendered environment separately from the authoritative
	// record. An unsuccessful write or commit leaves both snapshots intact.
	var next localeState
	if patch != nil {
		if err := o.check(*patch); err != nil {
			return LocaleResult{}, err
		}
		v := u.locale.summary()
		v.Configured = true
		if patch.Timezone != "" {
			v.Timezone = patch.Timezone
		}
		if patch.Locale != "" {
			v.Locale = patch.Locale
		}
		if patch.Screen != "" {
			v.Screen = patch.Screen
		}
		next.current = v
	}
	if o.WriteFailed {
		return LocaleResult{}, ErrLocaleIO
	}
	if patch != nil {
		next.environment = localeEnvironment(next.current)
	}
	if o.CommitFailed {
		return LocaleResult{}, ErrLocaleIO
	}
	u.locale = next
	return LocaleResult{id, next.summary()}, nil
}
