package cedarquant

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func result(t *testing.T, prices []float64, fast, slow []int, fee int) Result {
	t.Helper()
	value, err := Run(context.Background(), prices, fast, slow, fee)
	if err != nil {
		t.Fatal(err)
	}
	return value.(Result)
}
func near(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.000002 {
		t.Fatalf("got %.9f want %.9f", got, want)
	}
}

func TestKnownReturnsFeesAndTiming(t *testing.T) {
	rising := []float64{100, 110, 121, 133.1}
	r := result(t, rising, []int{1}, []int{2}, 100)
	near(t, r.Results[0].ReturnPct, 8.9)
	near(t, r.Results[0].MaxDrawdownPct, -1)
	near(t, r.BuyHold.ReturnPct, 33.1)
	if r.Results[0].Trades != 1 || r.Results[0].HeldIntervals != 1 {
		t.Fatal(r.Results)
	}
	r = result(t, []float64{100, 120, 110, 100, 200}, []int{1}, []int{2}, 0)
	near(t, r.Results[0].ReturnPct, -100.0/11)
	near(t, r.Results[0].MaxDrawdownPct, -100.0/11)
	if r.Results[0].Trades != 2 || r.Results[0].HeldIntervals != 1 {
		t.Fatal(r.Results)
	}
	r = result(t, []float64{100, 90, 80, 1000}, []int{1}, []int{2}, 0)
	near(t, r.Results[0].ReturnPct, 0)
	if r.Results[0].Trades != 0 {
		t.Fatal("future price used")
	}
}

func TestCashAndBenchmark(t *testing.T) {
	for _, p := range [][]float64{{100, 100, 100, 100, 100}, {100, 90, 81, 72.9, 65.61}} {
		r := result(t, p, []int{1}, []int{2}, 1000)
		if r.Results[0].Trades != 0 || r.Results[0].ReturnPct != 0 || r.Results[0].MaxDrawdownPct != 0 {
			t.Fatal(r.Results)
		}
	}
	r := result(t, []float64{100, 90, 81, 72.9}, []int{1}, []int{2}, 0)
	near(t, r.BuyHold.ReturnPct, -27.1)
	near(t, r.BuyHold.MaxDrawdownPct, -27.1)
}

// Direct window sums and direct wealth multiplication provide an independent
// reference for the bounded rolling-window/log-wealth implementation.
func TestGridAgainstDirectReference(t *testing.T) {
	prices := make([]float64, 500)
	for i := range prices {
		prices[i] = 100 + float64(i)/30 + 10*math.Sin(float64(i)*.3)
	}
	original := append([]float64(nil), prices...)
	fast, slow := []int{1, 3, 5}, []int{8, 12, 20}
	r := result(t, prices, fast, slow, 13)
	if r.Combinations != 9 || len(r.Results) != 9 {
		t.Fatal(r)
	}
	for _, trial := range r.Results {
		wealth, peak, worst := 1.0, 1.0, 0.0
		held, trades, position := 0, 0, false
		observe := func() { peak = math.Max(peak, wealth); worst = math.Min(worst, (wealth/peak-1)*100) }
		for i := trial.Slow + 1; i < len(prices); i++ {
			fs, ss := 0.0, 0.0
			for j := i - 1 - trial.Fast; j <= i-2; j++ {
				fs += prices[j]
			}
			for j := i - 1 - trial.Slow; j <= i-2; j++ {
				ss += prices[j]
			}
			target := fs/float64(trial.Fast) > ss/float64(trial.Slow)
			if target != position {
				wealth *= 1 - .0013
				trades++
				observe()
			}
			position = target
			if position {
				wealth *= prices[i] / prices[i-1]
				held++
			}
			observe()
		}
		near(t, trial.ReturnPct, (wealth-1)*100)
		near(t, trial.MaxDrawdownPct, worst)
		if trial.Trades != trades || trial.HeldIntervals != held {
			t.Fatal(trial, trades, held)
		}
	}
	if !reflect.DeepEqual(prices, original) {
		t.Fatal("prices mutated")
	}
	for i := 1; i < len(r.Results); i++ {
		if r.Results[i-1].ReturnPct < r.Results[i].ReturnPct {
			t.Fatal("ranking")
		}
	}
}

func TestLimitsAndInvalidInput(t *testing.T) {
	good := []float64{100, 101, 102, 103, 104}
	cases := []struct {
		p    []float64
		f, s []int
		fee  int
	}{
		{good, nil, []int{2}, 0}, {good, []int{1}, nil, 0}, {good, []int{1}, []int{2}, -1}, {good, []int{1}, []int{2}, 1001},
		{good, []int{0}, []int{2}, 0}, {good, []int{2}, []int{2}, 0}, {good, []int{1, 1}, []int{2}, 0},
		{good, []int{1}, []int{2, 2}, 0}, {good, []int{1}, []int{4}, 0}, {[]float64{1, 2, 3}, []int{1}, []int{2}, 0},
		{[]float64{1, 2, 0, 4}, []int{1}, []int{2}, 0}, {[]float64{1, 2, -1, 4}, []int{1}, []int{2}, 0},
		{[]float64{1, 2, math.NaN(), 4}, []int{1}, []int{2}, 0}, {[]float64{1, 2, math.Inf(1), 4}, []int{1}, []int{2}, 0},
		{[]float64{math.SmallestNonzeroFloat64, 1, math.MaxFloat64, 1}, []int{1}, []int{2}, 0},
	}
	for i, c := range cases {
		if _, err := Run(context.Background(), c.p, c.f, c.s, c.fee); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	fast := make([]int, 11)
	slow := make([]int, 10)
	for i := range fast {
		fast[i] = i + 1
	}
	for i := range slow {
		slow[i] = i + 20
	}
	if _, err := Run(context.Background(), make([]float64, 100), fast, slow, 0); err == nil {
		t.Fatal("too many combinations accepted")
	}
	p := make([]float64, 200001)
	for i := range p {
		p[i] = 100
	}
	fast = fast[:10]
	for i := range slow {
		slow[i] = i + 11
	}
	if _, err := Run(context.Background(), p, fast, slow, 0); err == nil || !strings.Contains(err.Error(), "20000000") {
		t.Fatal(err)
	}
}

func TestCancellationAndBoundedJSON(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, []float64{1, 2, 3, 4}, []int{1}, []int{2}, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	fast, slow := make([]int, 10), make([]int, 10)
	for i := range fast {
		fast[i] = i + 1
		slow[i] = i + 11
	}
	p := make([]float64, 100)
	for i := range p {
		p[i] = 100
	}
	r := result(t, p, fast, slow, 0)
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 32768 {
		t.Fatal(len(raw), err)
	}
	t.Logf("100 combinations serialize to %d bytes", len(raw))
	if r.Results[0].Fast != 1 || r.Results[0].Slow != 11 {
		t.Fatal(r.Results[0])
	}
	for i, trial := range r.Results {
		if trial.Rank != i+1 {
			t.Fatal(trial)
		}
	}
}

type cancelOnCheck struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelOnCheck) Err() error {
	c.checks++
	if c.checks == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestCancellationWithinSimulation(t *testing.T) {
	p := make([]float64, 4096)
	for i := range p {
		p[i] = 100 + float64(i)/1000
	}
	for _, slow := range []int{2, 3000} {
		base, cancel := context.WithCancel(context.Background())
		ctx := &cancelOnCheck{Context: base, cancel: cancel}
		_, err := simulate(ctx, p, 105, 1, slow, 10)
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal(slow, err)
		}
	}
}
func TestEqualMeansDoNotTrade(t *testing.T) {
	p := make([]float64, 600)
	for i := range p {
		p[i] = float64(100 + i/20 + min(i%40, 40-i%40))
	}
	r := result(t, p, []int{8}, []int{20}, 10).Results[0]
	near(t, r.ReturnPct, -0.42481156548)
	near(t, r.MaxDrawdownPct, -8.53939430661)
}
