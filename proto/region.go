package proto

import "regexp"

var timezone = regexp.MustCompile("^[A-Za-z0-9_+-]{1,40}(/[A-Za-z0-9_+-]{1,40}){0,2}$")
var locale = regexp.MustCompile("^[A-Za-z]{1,8}(_[A-Z]{2})?([.][A-Za-z0-9-]{1,16})?$")

func (r WorkspaceRegion) Valid() bool {
	switch r.Timezone {
	case "zone", "zone1970", "posixrules", "leapseconds", "tzdata", "iso3166":
		return false
	}
	return timezone.MatchString(r.Timezone) && locale.MatchString(r.Locale)
}
