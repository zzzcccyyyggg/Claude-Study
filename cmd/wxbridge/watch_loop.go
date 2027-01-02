package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"wscompute/wxbridge"
)

func (c *cli) watchLock(s *wxbridge.Store, control string) (*wxbridge.ControlWatch, int) {
	w, err := s.StartControlWatch(control)
	if errors.Is(err, wxbridge.ErrDesktopProcessBusy) {
		fmt.Fprintln(c.out, "离线看守已在运行，本次未重复启动。")
		return nil, 0
	}
	if err != nil {
		fmt.Fprintln(c.err, "无法取得离线看守锁。")
		return nil, 1
	}
	return w, 0
}

// A bounded foreground observation, never a desktop launcher. Each sleep
// uses the actual Watch deadline and holds only the watcher's own lock.
func (c *cli) watchTicks(home string, args []string, explicitHome bool) int {
	if len(args) != 1 {
		return c.usage("用法：wxbridge watch --ticks 次数")
	}
	count, err := strconv.ParseUint(args[0], 10, 16)
	if err != nil || count == 0 || count > 3600 {
		return c.usage("离线看守观察次数须在 1 到 3600 之间")
	}
	control := os.Getenv("WXBRIDGE_CONTROL_DIR")
	if !explicitHome || !filepath.IsAbs(control) || filepath.Clean(control) == home {
		return c.usage("多轮看守需分别指定离线状态目录和 WXBRIDGE_CONTROL_DIR 的绝对路径")
	}
	sleep := c.sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	s, code := c.open(home)
	if s == nil {
		return code
	}
	watch, code := c.watchLock(s, control)
	if watch == nil {
		s.Close()
		return code
	}
	defer watch.Close()
	var last string
	for i := uint64(0); i < count; i++ {
		if i > 0 {
			// Keep watch.lock across a brief writer conflict. No retry
			// consumes an observation or creates a replacement directory.
			s, err = watch.ReopenStore(home)
			for retry := 0; retry < 20 && errors.Is(err, wxbridge.ErrStoreBusy); retry++ {
				sleep(50 * time.Millisecond)
				s, err = watch.ReopenStore(home)
			}
			if err != nil {
				fmt.Fprintln(c.err, "无法重新打开原离线状态目录：", err)
				return 1
			}
		}
		step, err := watch.Poll(s, c.now())
		if closeErr := s.Close(); err != nil || closeErr != nil {
			fmt.Fprintln(c.err, "离线看守读取或保存失败，请检查专用控制目录、名单和状态目录。")
			return 1
		}
		if step.Launch || step.Phase != last {
			switch step.Phase {
			case "off", "disabled":
				fmt.Fprintln(c.out, "微信桥已被管理员关闭，离线看守等待重新开启。")
			case "restart":
				fmt.Fprintln(c.out, "检测到名单变化，离线看守将在下轮重新读取名单。")
			case "no-peers", "running":
				fmt.Fprintf(c.out, "离线看守已启动第 %d 轮，未连接真实微信。\n", step.Generation)
				if step.Phase == "no-peers" {
					fmt.Fprintln(c.out, idleReason())
				}
			}
			last = step.Phase
		}
		if i+1 < count {
			sleep(time.Duration(step.WaitMS) * time.Millisecond)
		}
	}
	fmt.Fprintf(c.out, "离线看守已完成 %d 次观察。\n", count)
	return 0
}
