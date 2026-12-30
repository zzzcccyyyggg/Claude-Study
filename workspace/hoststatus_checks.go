package workspace

import (
	"strconv"
	"strings"
	"unicode"
)

var hostFirewallMarkers = [...]string{
	"chain input {",
	"chain forward {",
	`iifname "veth-ws*" drop`,
	`iifname "veth-ws*" oifname "veth-ws*" drop`,
}

func (s HostStatusSnapshot) platformStatus() PlatformCheck {
	// Preserve splitlines and strip semantics even for a release with a
	// duplicate key separated by a non-LF line break.
	var release strings.Builder
	for _, line := range observationLines(s.OSRelease) {
		if k, v, ok := strings.Cut(line, "="); ok {
			release.WriteString(featureTrim(k))
			release.WriteByte('=')
			release.WriteString(featureTrim(v))
			release.WriteByte('\n')
		}
	}
	return CheckPlatform(release.String(), s.Machine)
}

func platformDetail(p PlatformCheck) HostStatusCheck {
	if p.Version != "22.04" && !p.Experimental {
		return HostStatusCheck{false, "系统不是 Ubuntu 22.04、24.04 或 26.04"}
	}
	if !p.Supported {
		return HostStatusCheck{false, "架构不是 x86_64"}
	}
	version := p.Version
	if p.Experimental {
		version += "（实验性）"
	}
	return HostStatusCheck{true, "Ubuntu " + version + "、x86_64"}
}

func (s HostStatusSnapshot) pamStatus() HostStatusCheck {
	if !s.PAMInstalled {
		return HostStatusCheck{false, "pam_clear_rhost.so 没有安装"}
	}
	clear, system := -1, -1
	include := false
	for n, line := range observationLines(s.PAMSSHD) {
		before, _, _ := strings.Cut(line, "#")
		if clear < 0 && strings.Contains(before, "pam_clear_rhost.so") {
			clear = n
		}
		if system < 0 && strings.Contains(before, "pam_systemd.so") {
			system = n
		}
		if featureTrim(before) == "@include common-session" {
			include = true
		}
	}
	switch {
	case clear < 0:
		return HostStatusCheck{false, "/etc/pam.d/sshd 里没有启用 pam_clear_rhost.so"}
	case system < 0 && include:
		return HostStatusCheck{false, "/etc/pam.d/sshd 里没有直接写 pam_systemd.so，无法确认先后"}
	case system < 0:
		return HostStatusCheck{true, "pam_clear_rhost.so 已启用；sshd 没有用 pam_systemd.so，不登记登录来源"}
	case clear > system:
		return HostStatusCheck{false, "pam_clear_rhost.so 必须写在 pam_systemd.so 之前"}
	default:
		return HostStatusCheck{true, "pam_clear_rhost.so 在 pam_systemd.so 之前"}
	}
}

// Effective SSH settings are partitioned on a literal space. Retain the
// original duplicate semantics even if two lines have identical values.
func (s HostStatusSnapshot) sshStatus() (HostStatusCheck, []int) {
	if !s.SSHDOK {
		return HostStatusCheck{false, "无法读取 sshd 的有效配置"}, []int{}
	}
	ports := map[int]bool{}
	var levels, last []string
	for _, line := range observationLines(s.SSHD) {
		key, value, _ := strings.Cut(featureTrim(line), " ")
		value = featureTrim(value)
		switch strings.ToLower(key) {
		case "loglevel":
			levels = append(levels, strings.ToLower(value))
		case "printlastlog":
			last = append(last, strings.ToLower(value))
		case "port":
			// This is an observation, not a request to bind a valid TCP port.
			if n, ok := hostPortNumber(value); ok {
				ports[n] = true
			}
		}
	}
	list := inventoryKeys(ports)
	if len(levels) != 1 || levels[0] != "quiet" && levels[0] != "silent" {
		return HostStatusCheck{false, "sshd 的 LogLevel 不是 QUIET"}, list
	}
	if len(last) != 1 || last[0] != "no" {
		return HostStatusCheck{false, "sshd 的 PrintLastLog 不是 no"}, list
	}
	return HostStatusCheck{true, "LogLevel QUIET、PrintLastLog no"}, list
}

func hostPortNumber(s string) (int, bool) {
	var digits strings.Builder
	for _, r := range s {
		switch {
		case '0' <= r && r <= '9':
			digits.WriteRune(r)
		case unicode.IsDigit(r):
			first := r
			for unicode.IsDigit(first - 1) {
				first--
			}
			digits.WriteByte('0' + byte((r-first)%10))
		default:
			return 0, false
		}
	}
	n, err := strconv.Atoi(digits.String())
	return n, err == nil
}

func (s HostStatusSnapshot) dnsStatus() HostStatusCheck {
	d := CheckDNS(nil, s.DNSFile)
	if d.Valid {
		return HostStatusCheck{true, strings.Join(d.Current, "、")}
	}
	switch d.Reason {
	case "missing":
		return HostStatusCheck{false, "工作区专用 DNS 文件不存在"}
	case "format":
		return HostStatusCheck{false, "工作区专用 DNS 文件里有 nameserver 以外的内容"}
	case "scope":
		return HostStatusCheck{false, "工作区专用 DNS 文件里有工作区连不到的地址（只能是公网 IPv4）"}
	default:
		return HostStatusCheck{false, "工作区专用 DNS 文件应有 1 到 3 个地址"}
	}
}

func (s HostStatusSnapshot) firewallStatus() HostStatusCheck {
	if !s.FirewallOK {
		return HostStatusCheck{false, "防火墙基线 inet wsiso 不存在"}
	}
	for _, part := range hostFirewallMarkers {
		if !strings.Contains(s.Firewall, part) {
			return HostStatusCheck{false, "防火墙基线 inet wsiso 缺少必要的链或规则"}
		}
	}
	return HostStatusCheck{true, "inet wsiso 的 input、forward 链和规则都在"}
}

func (r *HostStatusReport) collectChecks(s HostStatusSnapshot, p PlatformCheck) {
	add := func(name string, c HostStatusCheck) {
		r.Checks[name] = c
		if !c.OK {
			r.Missing = append(r.Missing, name)
		}
	}
	check := func(name string, ok bool, pass, fail string) {
		if ok {
			add(name, HostStatusCheck{true, pass})
		} else {
			add(name, HostStatusCheck{false, fail})
		}
	}
	ssh, ports := s.sshStatus()
	r.SSHPorts = ports
	add("os", platformDetail(p))
	add("pam", s.pamStatus())
	add("sshQuiet", ssh)
	check("ipForward", featureTrim(s.IPForward) == "1", "net.ipv4.ip_forward 为 1", "net.ipv4.ip_forward 不是 1")
	check("routeLocalnet", featureTrim(s.RouteLocalnetAll) == "0" && featureTrim(s.RouteLocalnetDefault) == "0",
		"route_localnet 为 0", "route_localnet 不是 0，工作区可能经路由到达主机的 127.0.0.1")
	ns := featureTrim(s.UserNS)
	check("userns", ns == "" || ns == "0", "没有限制普通用户创建用户命名空间", "AppArmor 限制了普通用户创建用户命名空间，工作区里的 Chrome 沙箱会起不来")
	add("dnsFile", s.dnsStatus())
	check("runtime", s.Runtime, "/usr/bin/orca-ide 可执行", "/usr/bin/orca-ide 不存在或不可执行")
	add("firewall", s.firewallStatus())
	r.Prepared = len(r.Missing) == 0
}
