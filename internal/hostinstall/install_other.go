//go:build !linux

package hostinstall

import (
	"context"
	"errors"
)

var errPlatform = errors.New("离线文件系统安装和核验需要 Linux 客机，请使用 -offline-host-plan 预览")

func (p *Plan) Install(context.Context, string) error           { return errPlatform }
func (p *Plan) Verify(context.Context, string) error            { return errPlatform }
func (p *Plan) RepairPermissions(context.Context, string) error { return errPlatform }
func (p *Plan) Upgrade(context.Context, *Plan, string) error    { return errPlatform }
func (p *Plan) Remove(context.Context, string) error            { return errPlatform }
func (p *Plan) ResumeRemove(context.Context, string) error      { return errPlatform }
