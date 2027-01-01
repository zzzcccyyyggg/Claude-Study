package cedarcsv

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestSummary(t *testing.T) {
	value, err := Summary(context.Background(), strings.NewReader("\ufeff\"group\",qty\r\nB,8\r\nA,12\r\nA,5\r\nB,3\r\n"), "qty", "group")
	if err != nil {
		t.Fatal(err)
	}
	result := value.(Result)
	if result.Rows != 4 || len(result.Groups) != 2 || result.Groups[0].Group != "A" || result.Groups[0].Sum != 17 || result.Groups[0].Mean != 8.5 || result.Groups[1].Sum != 11 {
		t.Fatalf("unexpected statistics %#v", result)
	}
	value, err = Summary(context.Background(), strings.NewReader("x,note\n-3,\"hello\nworld\"\n0,ok\n9,ok\n"), "x", "")
	if err != nil {
		t.Fatal(err)
	}
	stats := value.(Result).Groups[0]
	if stats.Count != 3 || stats.Min != -3 || stats.Max != 9 || stats.Sum != 6 || stats.Mean != 2 {
		t.Fatalf("unexpected overall statistics %#v", stats)
	}
}

func TestSummaryRejectsInvalidInput(t *testing.T) {
	for name, input := range map[string]string{
		"empty": "", "only-header": "x\n", "duplicate": "x,x\n1,2\n", "blank-header": "x,\n1,2\n",
		"missing": "y\n1\n", "empty-number": "x,g\n,A\n", "nan": "x\nNaN\n", "infinity": "x\nInf\n",
		"overflow": "x\n1e308\n1e308\n", "invalid-text": "x,note\n1,\xff\n", "nul": "x,note\n1,\x00\n",
		"quote": "x\n\"1\n", "width": "x\n1,2\n", "long-field": "x,note\n1," + strings.Repeat("z", MaxFieldBytes+1) + "\n",
		"long-record":      "x,a,b,c,d,e,f,g,h\n1," + strings.Repeat(strings.Repeat("z", MaxFieldBytes)+",", 7) + strings.Repeat("z", MaxFieldBytes) + "\n",
		"too-many-columns": "x," + strings.Repeat("a,", MaxColumns) + "b\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Summary(context.Background(), strings.NewReader(input), "x", "")
			if err == nil {
				t.Fatal("invalid table accepted")
			}
			if strings.Contains(err.Error(), "zzzz") || strings.Contains(err.Error(), "1e308") {
				t.Fatal("error contains source values")
			}
		})
	}
	if _, err := Summary(context.Background(), strings.NewReader("x\n1\n"), "x", "missing"); err == nil {
		t.Fatal("missing group accepted")
	}
}

func TestSummaryBounds(t *testing.T) {
	var input strings.Builder
	input.WriteString("x,g\n")
	for i := 0; i <= MaxGroups; i++ {
		fmt.Fprintf(&input, "1,g%d\n", i)
	}
	if _, err := Summary(context.Background(), strings.NewReader(input.String()), "x", "g"); err == nil {
		t.Fatal("group limit not enforced")
	}
	input.Reset()
	input.WriteString("x,g\n")
	for i := 0; i < MaxGroups; i++ {
		fmt.Fprintf(&input, "1,%d%s\n", i, strings.Repeat("z", 400))
	}
	if _, err := Summary(context.Background(), strings.NewReader(input.String()), "x", "g"); err == nil || !strings.Contains(err.Error(), "32 KiB") {
		t.Fatal("result limit not enforced", err)
	}
	if _, err := Summary(context.Background(), strings.NewReader("x\n"+strings.Repeat("1\n", MaxRows+1)), "x", ""); err == nil {
		t.Fatal("row limit not enforced")
	}
}

func TestPrices(t *testing.T) {
	prices, err := Prices(context.Background(), strings.NewReader("\ufeffdate,close\n2024-02-28,100\n2024-02-29,101.5\n2024-03-01,99\n"), "close")
	if err != nil || len(prices) != 3 || prices[1] != 101.5 {
		t.Fatal(prices, err)
	}
	for name, input := range map[string]string{
		"missing-date": "close\n1\n", "missing-price": "date,x\n2024-01-01,1\n", "duplicate-header": "date,close,close\n2024-01-01,1,1\n",
		"bad-date": "date,close\n2023-02-29,1\n", "date-format": "date,close\n2024-1-1,1\n", "same-date": "date,close\n2024-01-01,1\n2024-01-01,2\n",
		"descending": "date,close\n2024-01-02,1\n2024-01-01,2\n", "zero": "date,close\n2024-01-01,0\n", "negative": "date,close\n2024-01-01,-1\n",
		"nan": "date,close\n2024-01-01,NaN\n", "infinite": "date,close\n2024-01-01,Inf\n", "empty": "date,close\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Prices(context.Background(), strings.NewReader(input), "close"); err == nil {
				t.Fatal("invalid price table accepted")
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Summary(ctx, strings.NewReader("x\n1\n"), "x", ""); err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := Prices(ctx, strings.NewReader("date,close\n2024-01-01,1\n"), "close"); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestCompensatedSum(t *testing.T) {
	input := "x\n10000000000000000\n1\n1\n-10000000000000000\n"
	value, err := Summary(context.Background(), strings.NewReader(input), "x", "")
	if err != nil || math.Abs(value.(Result).Groups[0].Sum-2) > 0.01 {
		t.Fatal(value, err)
	}
}
