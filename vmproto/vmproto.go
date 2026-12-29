package vmproto

import (
	"fmt"
	"regexp"
	"strings"
)

var timezone = regexp.MustCompile("^[A-Za-z0-9_+-]{1,40}(/[A-Za-z0-9_+-]{1,40}){0,2}$")
var language = regexp.MustCompile("^[A-Za-z]{1,8}(_[A-Z]{2})?([.][A-Za-z0-9-]{1,16})?$")

func bad(field string) error { return fmt.Errorf("bad_request: %s", field) }
func (setup Setup) Validate() error {
	if setup.UnixMs <= 0 {
		return bad("time")
	}
	if !timezone.MatchString(setup.TZ) || strings.Contains(setup.TZ, "..") {
		return bad("tz")
	}
	if len(setup.Lang) > 32 || !language.MatchString(setup.Lang) {
		return bad("lang")
	}
	if setup.CPUs < 0 || setup.CPUs > 1024 || setup.MemMB < 0 || setup.MemMB > 1<<24 || setup.Boot < 0 {
		return bad("resources")
	}
	return nil
}
