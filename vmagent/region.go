package vmagent

import "strings"

func languagePreference(lang string) string {
	if strings.HasPrefix(lang, "C") {
		return ""
	}
	locale, _, _ := strings.Cut(lang, ".")
	base, _, _ := strings.Cut(locale, "_")
	return locale + ":" + base
}
