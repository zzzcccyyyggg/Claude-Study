package vmagent

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"wscompute/station"
)

type spreadsheetCell struct {
	Ref     string  `xml:"r,attr"`
	Kind    string  `xml:"t,attr"`
	Text    string  `xml:"is>t"`
	Value   string  `xml:"v"`
	Formula *string `xml:"f"`
}

func readSheetCells(t *testing.T, raw []byte) []spreadsheetCell {
	t.Helper()
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		t.Fatal(e)
	}
	f, e := z.Open("xl/worksheets/sheet1.xml")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var d struct {
		Cells []spreadsheetCell `xml:"sheetData>row>c"`
	}
	if e = xml.NewDecoder(f).Decode(&d); e != nil {
		t.Fatal(e)
	}
	return d.Cells
}

func TestTableTaskTypedWorksheet(t *testing.T) {
	f := newTestFolder(t, -1)
	const input = "素材/表.csv"
	const csv = "\ufeff123,数量,混合,编号,公式,备注\r\n-1.25e+2,3,99,0001,=1&2,\" <甲>\n乙 \"\r\n0,,甲,2,+3,\r\n"
	if err := f.desktop.WriteFile(input, []byte(csv), 0600); err != nil {
		t.Fatal(err)
	}
	r, e := f.perform(t.Context(), "typed", station.TaskRequest{Task: "表格转Excel", Args: []string{input}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.desktop.Stat(r.Output.Path); !os.IsNotExist(e) {
		t.Fatalf("visible before commit: %v", e)
	}
	if e = r.Finish(true); e != nil {
		t.Fatal(e)
	}
	data, e := f.desktop.ReadFile(r.Output.Path)
	if e != nil || int64(len(data)) != r.Output.Bytes {
		t.Fatal(e)
	}
	text := func(ref, s string) spreadsheetCell { return spreadsheetCell{Ref: ref, Kind: "inlineStr", Text: s} }
	number := func(ref, s string) spreadsheetCell { return spreadsheetCell{Ref: ref, Value: s} }
	want := []spreadsheetCell{
		text("A1", "123"), text("B1", "数量"), text("C1", "混合"), text("D1", "编号"), text("E1", "公式"), text("F1", "备注"),
		number("A2", "-1.25e+2"), number("B2", "3"), text("C2", "99"), text("D2", "0001"), text("E2", "=1&2"), text("F2", " <甲>\n乙 "),
		number("A3", "0"), text("C3", "甲"), text("D3", "2"), text("E3", "+3"),
	}
	if got := readSheetCells(t, data); !slices.Equal(got, want) {
		t.Fatalf("unexpected cells %#v", got)
	}
}

func TestTableTaskWorksheetBoundaries(t *testing.T) {
	f := newTestFolder(t, -1)
	const input = "素材/表.csv"
	run := func(ctx context.Context, body string) (station.TaskResult, error) {
		t.Helper()
		if err := f.desktop.WriteFile(input, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return f.perform(ctx, "limits", station.TaskRequest{Task: "表格转Excel", Args: []string{input}})
	}
	wide := strings.Repeat("甲,", 63) + "末列\n" + strings.Repeat(",", 63) + strings.Repeat("文", 32767)
	r, e := run(t.Context(), wide)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.Finish(false); e != nil {
		t.Fatal(e)
	}
	if _, e = f.desktop.Stat(r.Output.Path); !os.IsNotExist(e) {
		t.Fatalf("cancelled sheet published: %v", e)
	}
	for _, s := range []string{wide + "文", "a,b\n1,2\n3", strings.Repeat("x,", 64) + "x", strings.Repeat("名", 129)} {
		if _, e = run(t.Context(), s); e == nil {
			t.Fatal("oversize or malformed record accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = run(ctx, "a\n1"); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = run(t.Context(), "a\n"+strings.Repeat("1\n", 1<<20)); e != errTooLarge {
		t.Fatal(e)
	}
}

func TestTableTaskNumericSyntax(t *testing.T) {
	for _, s := range []string{"0", "-0", "-1.2E+003", strings.Repeat("1", 300), "0." + strings.Repeat("2", 300)} {
		if !inferSheetNumber(s) {
			t.Errorf("numeric %q", s)
		}
	}
	for _, s := range []string{"", "001", "-003", "0x12", "+1", ".5", "1.", "2e309", "NaN", "Inf", "1_2", "1e0100", "3\n", "4</v>", "=5", strings.Repeat("1", 301), "1." + strings.Repeat("9", 301)} {
		if inferSheetNumber(s) {
			t.Errorf("text %q", s)
		}
	}
}

func TestTableTaskOverviewAndIntegerStats(t *testing.T) {
	f := newTestFolder(t, -1)
	const input = "素材/表.csv"
	run := func(task, body string) (station.TaskResult, error) {
		t.Helper()
		if e := f.desktop.WriteFile(input, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		return f.perform(t.Context(), "summary", station.TaskRequest{Task: task, Args: []string{input}})
	}
	const csv = "量,量,A,a\n9223372036854775807,1,2,3\n-9223372036854775808,4,5,6\n"
	r, e := run("表格概览", csv)
	if e != nil || r.CSV.Rows != 2 || !slices.Equal(r.CSV.Columns, []string{"量", "量", "A", "a"}) {
		t.Fatal(r.CSV, e)
	}
	if _, e = run("表格概览", "甲,\n1,2\n"); e != errTable {
		t.Fatal(e)
	}
	r, e = run("表格统计", csv)
	if e != nil {
		t.Fatal(e)
	}
	c := r.Stats.Columns
	if c[1].Name != "量_1" || c[3].Name != "a_1" || c[0].Type != "BIGINT" || *c[0].Min != "-9223372036854775808" || *c[0].Max != "9223372036854775807" || *c[0].Avg != "-0.5" {
		t.Fatal(c)
	}
}

func TestTableTaskJSONRecordContainers(t *testing.T) {
	f := newTestFolder(t, -1)
	for _, ext := range []string{".json", ".jsonl", ".ndjson"} {
		input := "素材/表" + ext
		run := func(data string) (station.TaskResult, error) {
			if e := f.desktop.WriteFile(input, []byte(data), 0600); e != nil {
				t.Fatal(e)
			}
			return f.perform(t.Context(), "records", station.TaskRequest{Task: "表格查询", Args: []string{input, "SELECT * FROM 表"}})
		}
		for _, s := range []string{"\ufeff\n [{\"名\":1},{\"名\":2}]", "{\"名\":1}\n{\"名\":2}\n"} {
			r, e := run(s)
			if e != nil || r.Query.Rows != 2 || *r.Query.Preview[1][0] != "2" {
				t.Fatal(e, r.Query)
			}
			if e = r.Finish(false); e != nil {
				t.Fatal(e)
			}
		}
		for _, s := range []string{`[{"a":1}]{}`, `[{"a":1,"a":2}]`, `{"a":{}}`, `[]`, "  "} {
			if _, e := run(s); e == nil {
				t.Fatal("invalid JSON accepted")
			}
		}
	}
}
