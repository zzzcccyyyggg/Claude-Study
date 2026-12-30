package vmagent

import (
	"slices"
	"testing"
)

func TestQueryIntegerExtremaAndAverage(t *testing.T) {
	f := newTestFolder(t, -1)
	const name = "素材/总额.csv"
	const input = "组,金额\n" +
		"大整数,9007199254740993\n大整数,9007199254740995\n大整数,\n" +
		"负数,-9007199254740995\n负数,-9007199254740993\n" +
		"边界,9223372036854775807\n边界,-9223372036854775808\n" +
		"累加,9223372036854775807\n累加,9223372036854775807\n累加,-9223372036854775808\n累加,-9223372036854775808\n" +
		"三分之一,-9007199254740992\n三分之一,0\n三分之一,9007199254740993\n" +
		"整除,9007199254740993\n整除,0\n整除,0\n" +
		"空,\n空,\n"
	if err := f.desktop.WriteFile(name, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	const query = "SELECT 组, min(金额), max(金额), sum(金额), avg(金额), count(金额) FROM 表 GROUP BY 1"
	out, err := f.query(t.Context(), "large", []string{name, query})
	if err != nil {
		t.Fatal(err)
	}
	if err = out.Finish(true); err != nil {
		t.Fatal(err)
	}
	data, err := f.desktop.ReadFile(out.Output.Path)
	const want = "组,min(金额),max(金额),sum(金额),avg(金额),count(金额)\n" +
		"大整数,9007199254740993,9007199254740995,18014398509481988,9007199254740994,2\n" +
		"负数,-9007199254740995,-9007199254740993,-18014398509481988,-9007199254740994,2\n" +
		"边界,-9223372036854775808,9223372036854775807,-1,-0.5,2\n" +
		"累加,-9223372036854775808,9223372036854775807,-2,-0.5,4\n" +
		"三分之一,-9007199254740992,9007199254740993,1,0.3333333333333333,3\n" +
		"整除,0,9007199254740993,9007199254740993,3002399751580331,3\n" +
		"空,,,,,0\n"
	if err != nil || string(data) != want {
		t.Fatalf("unexpected aggregate CSV:\n%s\n%v", data, err)
	}
	preview := out.Query.Preview
	if len(preview) != 7 || *preview[0][1] != "9007199254740993" || *preview[1][2] != "-9007199254740993" ||
		*preview[2][4] != "-0.5" || *preview[5][4] != "3002399751580331" ||
		preview[6][1] != nil || preview[6][2] != nil || preview[6][4] != nil {
		t.Fatal("CSV and preview disagree")
	}
}

func TestQueryIntegerMixedGroups(t *testing.T) {
	// An integer group's first decimal, exponent or out-of-range cell
	// selects the existing floating path, including earlier rows.
	for _, tc := range []struct {
		values []string
		want   []string
	}{
		{[]string{"9007199254740993", "1.5"}, []string{"1.5", "9007199254740992", "9007199254740994", "4503599627370497"}},
		{[]string{"1.5", "9007199254740993"}, []string{"1.5", "9007199254740992", "9007199254740994", "4503599627370497"}},
		{[]string{"1e0", "9007199254740993", "-9007199254740992"}, []string{"-9007199254740992", "9007199254740992", "0", "0"}},
		{[]string{"-9007199254740992", "9007199254740993", "0.5", "2"}, []string{"-9007199254740992", "9007199254740992", "2.5", "0.625"}},
		{[]string{"9223372036854775808", "-9223372036854775808"}, []string{"-9223372036854776000", "9223372036854776000", "0", "0"}},
		{[]string{"", "-3.75", "1.25"}, []string{"-3.75", "1.25", "-2.5", "-1.25"}},
		{[]string{"-7", "+0002", "0"}, []string{"-7", "2", "-5", "-1.6666666666666667"}},
	} {
		r := relation{columns: []string{"x"}}
		for _, v := range tc.values {
			r.rows = append(r.rows, []string{v})
		}
		out, e := r.project(t.Context(), "min(x), max(x), sum(x), avg(x)", "", 1)
		if e != nil || len(out.rows) != 1 || !slices.Equal(out.rows[0], tc.want) {
			t.Fatalf("%v: %v, %v", tc.values, out.rows, e)
		}
	}
}

func TestQueryIntegerJSONAndInvalidNumbers(t *testing.T) {
	r, e := parseQueryTable(t.Context(), []byte(`[{"x":9007199254740993},{"x":null},{"x":-9007199254740992}]`), ".json")
	if e != nil {
		t.Fatal(e)
	}
	got, e := r.project(t.Context(), "min(x), max(x), avg(x)", "", 1)
	if e != nil || len(got.rows) != 1 || !slices.Equal(got.rows[0], []string{"-9007199254740992", "9007199254740993", "0.5"}) {
		t.Fatal(got, e)
	}
	for _, v := range []string{"NaN", "+Inf", "-Inf", "1e1000", "bad"} {
		for _, op := range []string{"min", "max", "avg", "sum"} {
			var a subtotal
			if a.add("9007199254740993", op) != nil || a.add(v, op) != errQuery {
				t.Fatalf("%s accepted %q", op, v)
			}
		}
	}
}
