package cedarquant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
)

const maxWork = 20_000_000

// Result describes a fixed, long-or-cash moving-average simulation. Every
// observation is an ordered close. It accepts neither source code nor formulas.
type Result struct {
	Model        string    `json:"model"`
	Observations int       `json:"observations"`
	FeeBPS       int       `json:"fee_bps"`
	Combinations int       `json:"combinations"`
	BuyHold      Benchmark `json:"buy_hold"`
	Ranking      string    `json:"ranking"`
	Results      []Trial   `json:"results"`
	Notes        []string  `json:"notes"`
	Summary      string    `json:"summary_zh"`
}

type Benchmark struct {
	ReturnPct      float64 `json:"return_pct"`
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
}

type Trial struct {
	Rank           int     `json:"rank"`
	Fast           int     `json:"fast"`
	Slow           int     `json:"slow"`
	ReturnPct      float64 `json:"return_pct"`
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
	Trades         int     `json:"trades"`
	HeldIntervals  int     `json:"held_intervals"`
}

// Run evaluates the Cartesian product of the two period lists. Signals use
// closes through t, execute at close t+1, and first earn the t+1 to t+2 return.
// Cash earns zero. The last position is marked at the final close, not sold.
func Run(ctx context.Context, prices []float64, fast, slow []int, feeBPS int) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(prices) < 4 {
		return nil, errors.New("at least four ordered close prices are required")
	}
	if feeBPS < 0 || feeBPS > 1000 {
		return nil, errors.New("fee_bps must be between 0 and 1000 per transaction")
	}
	if len(fast) == 0 || len(slow) == 0 || len(fast) > 100 || len(slow) > 100 || len(fast)*len(slow) > 100 {
		return nil, errors.New("one to 100 parameter combinations are required")
	}
	combinations := len(fast) * len(slow)
	if len(prices) > maxWork/combinations {
		return nil, errors.New("price count times combinations exceeds 20000000")
	}
	for _, list := range [][]int{fast, slow} {
		seen := make(map[int]bool, len(list))
		for _, period := range list {
			if period < 1 || period > len(prices)-2 {
				return nil, errors.New("periods must be positive and leave at least two later observations")
			}
			if seen[period] {
				return nil, errors.New("duplicate periods are not permitted")
			}
			seen[period] = true
		}
	}
	for _, f := range fast {
		for _, s := range slow {
			if f >= s {
				return nil, errors.New("every fast period must be smaller than every slow period")
			}
		}
	}
	largest := 0.0
	for i, p := range prices {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if p <= 0 || math.IsNaN(p) || math.IsInf(p, 0) {
			return nil, errors.New("close prices must be positive finite numbers")
		}
		largest = math.Max(largest, p)
	}
	// Scale moving sums so finite input prices cannot overflow their sums.
	for i, p := range prices {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if p/largest == 0 {
			return nil, errors.New("price dynamic range is too large")
		}
	}
	base, err := benchmark(ctx, prices)
	if err != nil {
		return nil, err
	}
	report := Result{
		Model:        "sma_long_cash_close_signal_one_observation_delay",
		Observations: len(prices), FeeBPS: feeBPS, Combinations: combinations, BuyHold: base,
		Ranking: "return_pct descending, max_drawdown_pct closer to zero, trades ascending, fast ascending, slow ascending",
		Results: make([]Trial, 0, combinations),
		Notes: []string{
			"数据必须按时间升序排列，每个观察点为同一资产的一项收盘价。",
			"截至 t 的短均线高于长均线（相对差不超过 1e-12 视为相等）则持有，否则空仓。t+1 收盘成交，自 t+1 至 t+2 计收益。预热期间为空仓。",
			"每次买入或卖出按组合净值扣 fee_bps/10000，现金收益为零，期末按市值计价且不强平。",
			"buy_hold 为首价至末价全程持有的无手续费基准。回撤使用每个观察点的净值计算，包含换仓手续费。",
			"输入价格的复权方式由数据提供者确定。模型没有滑点、分红、税费、停牌、涨跌停或成交量约束。",
			"排名只描述这批历史数据上的结果，没有使用独立样本评价未来表现。",
		},
	}
	for _, f := range fast {
		for _, s := range slow {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			trial, err := simulate(ctx, prices, largest, f, s, feeBPS)
			if err != nil {
				return nil, err
			}
			report.Results = append(report.Results, trial)
		}
	}
	sort.Slice(report.Results, func(i, j int) bool {
		a, b := report.Results[i], report.Results[j]
		if a.ReturnPct != b.ReturnPct {
			return a.ReturnPct > b.ReturnPct
		}
		if a.MaxDrawdownPct != b.MaxDrawdownPct {
			return a.MaxDrawdownPct > b.MaxDrawdownPct
		}
		if a.Trades != b.Trades {
			return a.Trades < b.Trades
		}
		if a.Fast != b.Fast {
			return a.Fast < b.Fast
		}
		return a.Slow < b.Slow
	})
	for i := range report.Results {
		report.Results[i].Rank = i + 1
	}
	best := report.Results[0]
	report.Summary = fmt.Sprintf("已计算 %d 个观察点、%d 组双均线参数。按历史收益排序首位为 %d/%d，收益 %.4f%%，最大回撤 %.4f%%，换仓 %d 次。全程持有基准收益 %.4f%%。", len(prices), combinations, best.Fast, best.Slow, best.ReturnPct, best.MaxDrawdownPct, best.Trades, base.ReturnPct)
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, errors.New("result is not JSON representable")
	}
	if len(raw) > 32*1024 {
		return nil, errors.New("result exceeds 32 KiB")
	}
	return report, nil
}

func benchmark(ctx context.Context, p []float64) (Benchmark, error) {
	first := math.Log(p[0])
	peak := first
	worst := 0.0
	for i, v := range p {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return Benchmark{}, err
			}
		}
		logPrice := math.Log(v)
		peak = math.Max(peak, logPrice)
		worst = math.Min(worst, math.Expm1(logPrice-peak)*100)
	}
	ret, err := percentage(math.Log(p[len(p)-1]) - first)
	return Benchmark{ReturnPct: ret, MaxDrawdownPct: rounded(worst)}, err
}

type compensated struct{ sum, correction float64 }

func (s *compensated) add(v float64) {
	y := v - s.correction
	t := s.sum + y
	s.correction = (t - s.sum) - y
	s.sum = t
}

func simulate(ctx context.Context, p []float64, scale float64, fast, slow, fee int) (Trial, error) {
	var fs, ss compensated
	for i := 0; i < slow; i++ {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return Trial{}, err
			}
		}
		v := p[i] / scale
		ss.add(v)
		if i >= slow-fast {
			fs.add(v)
		}
	}
	trial := Trial{Fast: fast, Slow: slow}
	position := false
	logWealth, peak, worst := 0.0, 0.0, 0.0
	cost := math.Log1p(-float64(fee) / 10000)
	observe := func() { peak = math.Max(peak, logWealth); worst = math.Min(worst, math.Expm1(logWealth-peak)*100) }
	for i := slow + 1; i < len(p); i++ {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return Trial{}, err
			}
		}
		short, long := fs.sum/float64(fast), ss.sum/float64(slow)
		target := short-long > 1e-12*math.Max(short, long)
		if target != position {
			logWealth += cost
			trial.Trades++
			observe()
		}
		position = target
		if position {
			logWealth += math.Log(p[i]) - math.Log(p[i-1])
			trial.HeldIntervals++
		}
		observe()
		fs.add(-p[i-1-fast] / scale)
		fs.add(p[i-1] / scale)
		ss.add(-p[i-1-slow] / scale)
		ss.add(p[i-1] / scale)
	}
	ret, err := percentage(logWealth)
	if err != nil {
		return Trial{}, err
	}
	trial.ReturnPct, trial.MaxDrawdownPct = ret, rounded(worst)
	return trial, nil
}

func percentage(logWealth float64) (float64, error) {
	if math.IsNaN(logWealth) || logWealth > math.Log(math.MaxFloat64/100) {
		return 0, errors.New("calculated return exceeds supported numeric range")
	}
	value := math.Expm1(logWealth) * 100
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errors.New("calculated return exceeds supported numeric range")
	}
	return rounded(value), nil
}
func rounded(v float64) float64 {
	if math.Abs(v) < 1e12 {
		return math.Round(v*1e6) / 1e6
	}
	return v
}
