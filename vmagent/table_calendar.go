package vmagent

import "time"

const secondsPerDay = 24 * 60 * 60

// Only the first non-empty cell can select these two types. A later
// mismatch permanently falls back to the original lexicographic bounds.
func (c *column) addDateOrBool(s string) bool {
	if c.n == 1 {
		switch {
		case s == "true" || s == "false":
			c.typ = "BOOLEAN"
		case len(s) == len(time.DateOnly) && s[4] == '-' && s[7] == '-':
			c.typ = "DATE"
		}
	}
	switch c.typ {
	case "BOOLEAN":
		if s != "true" && s != "false" {
			c.typ = "VARCHAR"
		}
	case "DATE":
		d, err := time.Parse(time.DateOnly, s)
		if err != nil || d.Year() < 1 {
			c.typ = "VARCHAR"
			return true
		}
		// Parsing a date without a zone gives midnight UTC. Full days
		// remain exact even outside the range of Unix nanoseconds.
		c.daySum += d.Unix() / secondsPerDay
	default:
		return false
	}
	return true
}

func (c *column) meanDate() string {
	// Split off whole days before scaling. Even the 32 MiB input byte
	// limit as a row count times 86,400,000,000 fits in a signed int64.
	day, rem := c.daySum/c.n, c.daySum%c.n
	if rem < 0 {
		day--
		rem += c.n
	}
	// Round the non-negative fraction once to the nearest microsecond.
	micros := (rem*secondsPerDay*1_000_000 + c.n/2) / c.n
	return time.Unix(day*secondsPerDay, micros*1_000).UTC().Format("2006-01-02 15:04:05.999999")
}
