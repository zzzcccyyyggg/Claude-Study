package vmagent

import (
	"strings"
	"testing"

	"wscompute/station"
)

func calendarStats(t *testing.T, csv string) *station.CSVStats {
	t.Helper()
	f := newTestFolder(t, -1)
	const path = "素材/日期统计.csv"
	if err := f.desktop.WriteFile(path, []byte(csv), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := f.perform(t.Context(), "calendar", station.TaskRequest{Task: "表格统计", Args: []string{path}})
	if err != nil || r.Stats == nil || r.Output != nil || r.Query != nil {
		t.Fatal("unexpected fixed task result", r, err)
	}
	return r.Stats
}

func checkCalendarColumn(t *testing.T, c station.CSVColumnStats, typ, nulls, lo, hi, mean string) {
	t.Helper()
	if c.Type != typ {
		t.Fatalf("%s: type %q, want %q", c.Name, c.Type, typ)
	}
	for i, p := range []*string{c.Nulls, c.Min, c.Max, c.Avg} {
		want := [...]string{nulls, lo, hi, mean}[i]
		if p == nil && want != "" {
			t.Fatalf("%s: statistic %d missing, want %q", c.Name, i, want)
		}
		if p != nil && (want == "" || *p != want) {
			t.Fatalf("%s: statistic %d = %q, want %q", c.Name, i, *p, want)
		}
	}
}

func TestTableCalendarFixedSample(t *testing.T) {
	// The same six columns as TestWindowsQueryTools, without the tool.
	const csv = "大数,日期,标志,小数,名称,空列\n9007199254740993,2024-12-12,true,1.5,二,\n" +
		"9007199254740995,2024-12-13,false,3.5,一,\n,2024-12-14,,5.5,一,\n"
	result := calendarStats(t, csv)
	c := result.Columns
	if result.Rows != 3 || len(c) != 6 || c[1].Name != "日期" || c[1].Distinct != 3 ||
		c[2].Name != "标志" || c[2].Distinct != 2 {
		t.Fatal(result)
	}
	checkCalendarColumn(t, c[1], "DATE", "0.00", "2024-12-12", "2024-12-14", "2024-12-13 00:00:00")
	checkCalendarColumn(t, c[2], "BOOLEAN", "33.33", "false", "true", "")
	checkCalendarColumn(t, c[3], "DOUBLE", "0.00", "1.5", "5.5", "3.5")
	checkCalendarColumn(t, c[4], "VARCHAR", "0.00", "一", "二", "")
	checkCalendarColumn(t, c[5], "VARCHAR", "100.00", "", "", "")
	// Preserve the built-in formatter's pre-existing exponent notation.
	checkCalendarColumn(t, c[0], "BIGINT", "33.33", "9007199254740993", "9007199254740995", "9.007199254740994e+15")
}

func TestTableCalendarPrecision(t *testing.T) {
	for _, tc := range []struct {
		first, last string
		n, m        int
		want        string
	}{
		{"2024-02-28", "2024-03-01", 1, 1, "2024-02-29 00:00:00"},
		{"1969-12-31", "1970-01-01", 1, 1, "1969-12-31 12:00:00"},
		{"0001-01-01", "9999-12-31", 1, 1, "5000-07-02 00:00:00"},
		{"2024-12-01", "2024-12-02", 6, 1, "2024-12-01 03:25:42.857143"},
		{"1969-12-31", "1970-01-01", 1, 6, "1969-12-31 20:34:17.142857"},
		{"2000-02-29", "2000-03-01", 255, 1, "2000-02-29 00:05:37.5"},
		{"2024-03-10", "2024-03-11", 16383, 1, "2024-03-10 00:00:05.273438"},
	} {
		csv := "发货日期\n" + strings.Repeat(tc.first+"\n", tc.n) + strings.Repeat(tc.last+"\n", tc.m)
		col := calendarStats(t, csv).Columns[0]
		checkCalendarColumn(t, col, "DATE", "0.00", tc.first, tc.last, tc.want)
	}
}

func TestTableCalendarStrictTypes(t *testing.T) {
	c := calendarStats(t, "\ufeff日期,交付,缺失,数字\n,,,-2\n2000-02-29,true,,0\n, true,,2\n").Columns
	checkCalendarColumn(t, c[0], "DATE", "66.67", "2000-02-29", "2000-02-29", "2000-02-29 00:00:00")
	checkCalendarColumn(t, c[1], "VARCHAR", "33.33", " true", "true", "")
	checkCalendarColumn(t, c[2], "VARCHAR", "100.00", "", "", "")
	checkCalendarColumn(t, c[3], "BIGINT", "0.00", "-2", "2", "0")
	for _, values := range [][]string{
		{"0000-01-01"}, {"1900-02-29"}, {"2023-02-29"}, {"2024-02-30"}, {"2024-00-01"},
		{"2025-12-00"}, {"2024-2-01"}, {"2024/01/01"}, {"2024-01-01T00:00:00Z"}, {"2024-01-01 "},
		{"true", "2024-01-01"}, {"2024-01-01", "true"}, {"2024-01-01", "0"}, {"1", "false"},
		{"1.5", "2024-03-01"}, {"true", "0"}, {"FALSE"}, {"True"}, {"待确认", "false"},
	} {
		var c column
		for _, value := range values {
			c.add(value)
		}
		if got := c.summary("混合", int64(len(values))); got.Type != "VARCHAR" || got.Avg != nil {
			t.Fatalf("%q inferred as %+v", values, got)
		}
	}
}

func TestTableCalendarLongColumns(t *testing.T) {
	const n = 100000
	rows := "日期,通过\n" + strings.Repeat("9999-12-30,true\n9999-12-31,false\n", n/2)
	result := calendarStats(t, rows)
	if result.Rows != n {
		t.Fatal(result.Rows)
	}
	checkCalendarColumn(t, result.Columns[0], "DATE", "0.00", "9999-12-30", "9999-12-31", "9999-12-30 12:00:00")
	checkCalendarColumn(t, result.Columns[1], "BOOLEAN", "0.00", "false", "true", "")
	tail := calendarStats(t, rows+"9999-13-01,待定\n")
	checkCalendarColumn(t, tail.Columns[0], "VARCHAR", "0.00", "9999-12-30", "9999-13-01", "")
	checkCalendarColumn(t, tail.Columns[1], "VARCHAR", "0.00", "false", "待定", "")
}
