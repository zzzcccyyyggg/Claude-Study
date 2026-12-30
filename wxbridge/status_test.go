package wxbridge

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBridgeStatusStartMessage(t *testing.T) {
	if got := StartMessage(); got != "已在后台拉起微信桥（已经在跑的话什么也没做）。十几秒后执行  /usr/local/lib/workspace-mgr/wxbridge/wxbridge status  看它的状态\n" {
		t.Fatalf("start stdout %q", got)
	}
}

func TestBridgeStatusFreshness(t *testing.T) {
	at := time.Unix(1000, 0)
	since := int64(910)
	old := json.RawMessage(`{"state":"running","updatedAt":910}`)
	if !FreshStatus(old, at, &since) || FreshStatus(old, at.Add(time.Millisecond), nil) {
		t.Fatal("90-second boundary")
	}
	since++
	if FreshStatus(old, at, &since) || !FreshStatus(json.RawMessage(`{"updatedAt":1500}`), at, &since) {
		t.Fatal("lower bound or clock skew")
	}
	extraKeys := map[string]int{"updatedAt": 1000}
	for i := range 1024 {
		extraKeys[fmt.Sprint(i)] = 0
	}
	many, err := json.Marshal(extraKeys)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`null`, `{"UpdatedAt":1000}`, `{"updatedAt":null}`, `{"updatedAt":"1000"}`,
		string(many), `{"updatedAt":9223372036854775808}`,
		`{"updatedAt":1e3}`, `{"updatedAt":1000.0}`, `{"updatedAt":20,"updatedAt":1000}`,
		`{"updatedAt":1000}[]`, `{"updatedAt":1000,`, `{"updatedAt":1000,"pad":"` + strings.Repeat("a", 64<<10) + `"}`} {
		sample := StatusSample{Status: json.RawMessage(raw)}
		if got := sample.Describe(at); got.Code != 0 || got.Fresh || !strings.Contains(got.Text, "从没写过状态") || FreshStatus(sample.Status, at, nil) {
			t.Fatalf("unexpected result: %v", got)
		}
	}
	if got := (StatusSample{Status: old}).Describe(at.Add(30 * time.Second)); got.Fresh || got.Text != "微信桥：没在跑（状态停在 2 分钟前，当时是「运行中」）。\n要拉起它（已经在跑的话什么也不做）：\n/usr/local/lib/workspace-mgr/wxbridge/wxbridge start" {
		t.Fatal(got)
	}
}

func TestBridgeStatusDesktop(t *testing.T) {
	at := time.Unix(1000, 0)
	for state, label := range map[string]string{
		"running": "运行中。主控发 /桥", "starting": "启动中。刚起来",
		"paused": "人工模式。只看不动", "off": "已被管理员关闭。管理页面",
		"not-ready": "没连上工作区。原因不明", "logged-out": "微信已掉线，等你扫码。在浏览器",
		"diag": "让给诊断了。诊断或校准", "wrong-chat": "切不到主控对话。微信里",
		"needs-calibration": "微信窗口不在原位。微信窗口放不到固定的位置和大小", "no-window": "找不到微信窗口。微信没在运行",
		"new-code": "new-code。", "unsafe\nerror": "未知。",
	} {
		s := StatusSample{Status: json.RawMessage(fmt.Sprintf(`{"state":%q,"updatedAt":1000,"why":"unrecognized-detail"}`, state))}
		if got := s.Describe(at); got.Code != 0 || !got.Fresh || !strings.HasPrefix(got.Text, "微信桥："+label) || strings.Contains(got.Text, "unrecognized-detail") {
			t.Fatalf("%s: %+v", state, got)
		}
	}
	s := StatusSample{Status: json.RawMessage(`{"state":"not-ready","updatedAt":1000,"why":"bad-targets","contactsBad":1,"timing":{"ack":0,"other":null}}`)}
	if got := s.Describe(at); got.Text != "微信桥：没连上工作区。"+ConnectionText("bad-targets") {
		t.Fatal(got)
	}
}

func TestBridgeStatusTitleAndTiming(t *testing.T) {
	at := time.Unix(1000, 0)
	s := StatusSample{Status: json.RawMessage(`{"state":"wrong-chat","updatedAt":1000,"why":"bad-config","contactsBad":true,"timing":{"read":true,"send":0,"at":1000}}`),
		Title: json.RawMessage(`{"title":"\n 合成甲 \n\u3000\n乙\n"}`), Contacts: []string{"合成甲", "合成乙"}}
	got := s.Describe(at)
	lines := strings.Split(got.Text, "\n")
	if !got.Fresh || len(lines) != 5 || lines[1] != "另外还没连上工作区："+ConnectionText("bad-config") ||
		lines[2] != "上一条：认消息 1 秒、交给智能体 0 秒、回「已开始处理」0 秒" ||
		!strings.Contains(lines[3], "「 合成甲  / 乙」，名单里是：合成甲、合成乙。") ||
		!strings.HasPrefix(lines[4], "另外：管理页面写的微信号名单读不懂") {
		t.Fatal(got)
	}
	s.Title = json.RawMessage(`{"title":"\n\u3000"}`)
	if got = s.Describe(at); !strings.Contains(got.Text, "（什么字也没认出来）") {
		t.Fatal(got)
	}
	s.Title = json.RawMessage(`{"title":null}`)
	if got = s.Describe(at); strings.Contains(got.Text, "名单里是") {
		t.Fatal(got)
	}
	s.Off = true
	if got = s.Describe(at); got.Fresh || got.Text != "微信桥：已被管理员关闭。要打开："+statusSwitch {
		t.Fatal(got)
	}
}

func TestBridgeStatusWaitStarted(t *testing.T) {
	at := time.Unix(1000, 0)
	samples := make([]json.RawMessage, 31)
	samples[0] = json.RawMessage(`{"updatedAt":999}`)
	samples[30] = json.RawMessage(`{"updatedAt":1030}`)
	if got := WaitStarted(samples, at, 1000, 30); got != (StatusWait{Checks: 30, Elapsed: 30}) {
		t.Fatal(got)
	}
	samples[29] = json.RawMessage(`{"updatedAt":1000,"state":"not-ready"}`)
	if got := WaitStarted(samples, at, 1000, 30); got != (StatusWait{Started: true, Checks: 30, Elapsed: 29}) {
		t.Fatal(got)
	}
	if got := WaitStarted(samples[29:], at, 1000, 30); got != (StatusWait{Started: true, Checks: 1}) {
		t.Fatal(got)
	}
	for _, limit := range []int{0, -1} {
		if got := WaitStarted(samples[29:], at, 1000, limit); got != (StatusWait{}) {
			t.Fatal(got)
		}
	}
	if got := WaitStarted(nil, at, 1000, 999); got != (StatusWait{Checks: 30, Elapsed: 30}) {
		t.Fatal(got)
	}
}

func TestBridgeStatusFinishCalibration(t *testing.T) {
	at := time.Unix(1000, 500000000)
	s := StatusSample{Status: json.RawMessage(`{"updatedAt":999,"state":"diag"}`)}
	samples := make([]json.RawMessage, 31)
	samples[30] = json.RawMessage(`{"updatedAt":1030,"state":"needs-calibration"}`)
	got := s.FinishCalibration(at, samples)
	if !got.StartRequested || got.Wait.Started || got.Wait.Checks != 30 || !strings.Contains(got.Text, "30 秒内没等到") || !strings.Contains(got.Text, "半分钟内会用上新位置") {
		t.Fatal(got)
	}
	samples[0] = json.RawMessage(`{"updatedAt":1000,"state":"paused"}`)
	if got = s.FinishCalibration(at, samples); !got.Wait.Started || got.Wait.Elapsed != 0 || !strings.Contains(got.Text, "人工模式") {
		t.Fatal(got)
	}
	s.Off = true
	if got = s.FinishCalibration(at, samples); got.StartRequested || !strings.Contains(got.Text, "已被管理员关闭") {
		t.Fatal(got)
	}
}
