package main

import (
	"bytes"
	"context"
	"errors"
	"wscompute/wxbridge"
)

func serveStoredPanel(dir string, empty bool, ocr *localOCR) error {
	return serveStoredPanelTools(dir, empty, ocr, stationToolset{})
}

func serveStoredPanelTools(dir string, empty bool, ocr *localOCR, tools stationToolset) error {
	return serveStoredPanelHomes(dir, empty, ocr, tools, homeOptions{})
}

func serveStoredPanelHomes(dir string, empty bool, ocr *localOCR, tools stationToolset, homes homeOptions) error {
	store, e := wxbridge.OpenStore(dir)
	if e != nil {
		return e
	}
	defer store.Close()
	ctx := context.WithValue(context.Background(), stationProcesses{}, true)
	z, e := loadStoredHost(ctx, store, store.Created(), empty)
	if e != nil {
		return e
	}
	z.store = store
	z.tools = tools
	if err := z.attachHomes(homes); err != nil {
		z.close()
		return err
	}
	return servePanelSession(z, ocr)
}

// No local paths or directory handles are accepted over HTTP.
func persistentPage(data []byte) []byte {
	data = bytes.Replace(data, []byte("本机离线"), []byte("本机保存"), 1)
	return bytes.Replace(data, []byte("当前进程内的测试环境。退出程序后清空"), []byte("合成消息、图片和附件保存在指定目录。退出后可继续"), 1)
}

// Caller holds p.mu. A response must not report success before a durable
// session has recorded the entire event, including station-side outcomes.
func (p *localPanel) perform(ctx context.Context, q zoneInput, reject func(int, string)) (row, bool) {
	z := p.z
	data, e := z.persistEvent(ctx, q)
	if z.store != nil && z.fenced {
		p.storeFailed = true
		reject(503, "STORE_FAILED")
		return nil, false
	}
	if e != nil {
		switch {
		case errors.Is(e, errHistoryCapacity):
			reject(409, "STORE_FULL")
		case errors.Is(e, errHistorySensitive):
			reject(422, "STORE_INPUT")
		default:
			reject(409, "PRECONDITION")
		}
		return nil, false
	}
	return data, true
}
