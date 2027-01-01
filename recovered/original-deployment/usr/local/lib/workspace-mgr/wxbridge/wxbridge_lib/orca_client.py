"""后端层：调 orca 命令行（设计 23 第九节、设计 14 第七节）。只有这里碰 ws01，而且只经 orca 命令行。

- 参数数组，不经 shell；正文里的引号、换行、`$()` 都只是文字；每次都带 `--environment <目标>` 和 `--json`、都有超时；
- 不记任何正文、终端内容（日志由调用方只记结果的种类）；
- 把 orca 的结果归成几种固定的结局，调度层只认这几种。

JSON 的样子是从 orca 命令行本身（`out/cli/index.js`，0.1.0+9810c8626138）读出来的，不是猜的：
- 成功：`{"ok": true, "result": {...}}`；失败：`{"ok": false, "error": {"code", "message", "data"}}`；
- `terminal send`：`result.send.accepted`，`result.send.prompt = {requestId, stages[], provider, observation}`；
  stages 里有 `turn_started` 才算智能体开始处理了；observation 是 `permission`（终端里在等权限确认）、
  `incarnation_replaced`（终端的进程换过了）等；
- 传输中途失败、不确定送没送到时，错误的 `data.orchestrationRequestId` 是重发编号：之后只能带着它（`--retry-request`）
  原样重发，orca 会重放回执而不会再发一遍；
- `terminal list`：`result.terminals[] = {handle, paneTitle, title, connected, worktreePath, ...}`；
- `terminal wait`：`result.wait = {satisfied, status, exitCode, blockedReason}`；
- `terminal read --screen`：`result.terminal = {handle, status, tail[], source, ...}`，source 是 `screen` 才是画面。
**这些结构要在 D2a 配对以后对着真的 ws01 再核一遍**（设计 23 P0 第 8 条）。"""
import json
import os
import re
import subprocess

ORCA = os.environ.get("WXBRIDGE_ORCA") or os.path.join(os.path.expanduser("~"), ".orca", "cli", "bin", "orca")

# 网络、运行时不可达这一类：等一会儿再试。remote_runtime_unavailable 是 D2a 真机（2026-11-16）通道关着时
# orca 实际报的；名字里带 unavailable、timeout 的也一律按「暂时连不上」算——宁可排队等，不把消息当成被拒绝丢掉
UNREACHABLE_CODES = {"runtime_unavailable", "remote_runtime_unavailable", "runtime_timeout", "cli_timeout", "cli_missing",
                     "bad_output", "remote_unavailable", "connection_closed", "pairing_failed"}
NO_TERMINAL_CODES = {"terminal_not_found", "terminal_exited", "not_found", "terminal_unavailable"}


# 开专用终端用的三个词（设计 24 D3-6）。都来自配置，不来自微信；这里再拦一次：就算配置被改坏，也不让带 shell 符号的东西进命令。
# 参数是数组、不经 shell，但 --command 的值会被 orca 原样敲进新终端的 shell 里，所以命令词要严。
# 启动命令由 Orca 敲进终端的 shell：只许字母、数字、空格、点、斜杠、等号、下划线、连字符，没有任何要 shell 解释的字符。
# 等号和下划线是给 codex 的 -c model_reasoning_effort=high（管理员 2026-11-18 要能指定模型和强度）
COMMAND_RE = re.compile(r"[A-Za-z][A-Za-z0-9 ./=_-]{0,119}\Z")
TITLE_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9 ._-]{0,39}\Z")
SELECTOR_RE = re.compile(r"(path:/[\w.@+/-]{1,200}|name:[\w.@+ -]{1,80}|branch:[\w.@+/-]{1,80})\Z")
HANDLE_RE = re.compile(r"term_[A-Za-z0-9-]{1,80}\Z")
# terminal wait 的 blockedReason（orca 里的词：agent-approval-prompt、agent-interactive-prompt、agent-trust-workspace ……）
BLOCKED_RE = re.compile(r"[a-z][a-z0-9_-]{0,63}\Z")


def find_handle(value, depth=3):
    """orca terminal create 的返回里终端编号在哪个字段，还没在真机上核对：在 result 里（最多三层）找第一个像编号的 handle。"""
    if depth < 0 or not isinstance(value, dict):
        return None
    got = value.get("handle")
    if isinstance(got, str) and HANDLE_RE.fullmatch(got):
        return got
    for inner in value.values():
        found = find_handle(inner, depth - 1)
        if found:
            return found
    return None


def _run(cmd, timeout):
    try:
        p = subprocess.run(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=timeout)
        return p.stdout
    except subprocess.TimeoutExpired:
        return None
    except FileNotFoundError:
        return b"MISSING"


class OrcaClient:
    def __init__(self, environment, orca=None, run=_run):
        self.environment = environment
        self.orca = orca or ORCA
        self.run = run

    def call(self, args, timeout=30):
        """返回 orca 的 JSON（成功或失败的信封）。命令行没输出、超时、不是 JSON 的，也归成失败信封。"""
        out = self.run([self.orca] + list(args) + ["--environment", self.environment, "--json"], timeout)
        if out is None:
            return {"ok": False, "error": {"code": "cli_timeout"}}
        if out == b"MISSING":
            return {"ok": False, "error": {"code": "cli_missing"}}
        try:
            env = json.loads(out.decode("utf-8", errors="replace") or "null")
        except ValueError:
            return {"ok": False, "error": {"code": "bad_output"}}
        if not isinstance(env, dict) or "ok" not in env:
            return {"ok": False, "error": {"code": "bad_output"}}
        return env

    @staticmethod
    def why(env):
        """失败信封归成 unreachable / no-terminal / rejected。"""
        code = ((env.get("error") or {}).get("code") or "").lower()
        if code in NO_TERMINAL_CODES:
            return "no-terminal"
        if code in UNREACHABLE_CODES or not code or "unavailable" in code or "timeout" in code:
            return "unreachable"
        return "rejected"

    @staticmethod
    def retry_id(env):
        data = (env.get("error") or {}).get("data") or {}
        rid = data.get("orchestrationRequestId") if isinstance(data, dict) else None
        return rid if isinstance(rid, str) and rid and len(rid) <= 200 else None

    # ---------- 命令 ----------

    def terminals(self, worktree=None):
        """返回 (终端列表, 失败原因)。每个终端只留 handle、title、connected、worktree。"""
        args = ["terminal", "list"] + (["--worktree", worktree] if worktree else [])
        env = self.call(args)
        if not env.get("ok"):
            return None, self.why(env)
        out = []
        for t in ((env.get("result") or {}).get("terminals") or []):
            if isinstance(t, dict) and isinstance(t.get("handle"), str):
                out.append({"handle": t["handle"], "title": t.get("paneTitle") or t.get("title") or "",
                            "connected": t.get("connected") is not False, "worktree": t.get("worktreePath") or ""})
        return out, None

    def close(self, handle):
        """关掉一个终端（换模型时关掉旧会话）。成功返回 True。"""
        env = self.call(["terminal", "close", "--terminal", handle])
        return bool(env.get("ok"))

    def create(self, worktree, title, command):
        """在目标工作区里开一个终端并运行 command（设计 24 D3-6）。返回 {"ok": True, "handle": 编号或 None} 或
        {"ok": False, "why": "unreachable" | "rejected"}。编号在返回里找不到时是 None，调用方按标题再找。"""
        if not (SELECTOR_RE.fullmatch(str(worktree)) and TITLE_RE.fullmatch(str(title)) and COMMAND_RE.fullmatch(str(command))):
            return {"ok": False, "why": "rejected"}
        env = self.call(["terminal", "create", "--worktree", worktree, "--title", title, "--command", command], timeout=60)
        if not env.get("ok"):
            return {"ok": False, "why": "unreachable" if self.why(env) in ("unreachable",) else "rejected"}
        return {"ok": True, "handle": find_handle(env.get("result") or {})}

    def send(self, handle, text, wait_submit=10, retry=None):
        """发一条给智能体（--enter，orca 会用 bracketed paste 送进去）。返回：
        {"ok": True, "started": 布尔}
        {"ok": False, "why": "unreachable" | "busy" | "blocked" | "no-terminal" | "rejected", "retry": 编号或 None}"""
        args = ["terminal", "send", "--terminal", handle, "--text", text, "--enter", "--wait-submit", str(int(wait_submit))]
        if retry:
            args += ["--retry-request", retry]
        env = self.call(args, timeout=wait_submit + 40)
        if not env.get("ok"):
            return {"ok": False, "why": self.why(env), "retry": self.retry_id(env)}
        send = (env.get("result") or {}).get("send") or {}
        if not send.get("accepted"):
            return {"ok": False, "why": "rejected", "retry": None}
        prompt = send.get("prompt") or {}
        rid = prompt.get("requestId") if isinstance(prompt.get("requestId"), str) else None
        stages = prompt.get("stages") or []
        observation = prompt.get("observation")
        provider = prompt.get("provider")
        if observation == "permission":
            # 智能体在终端里等权限或信任确认：要人去 Orca 里处理，处理完带编号重发（重放回执，不会发两遍）
            return {"ok": False, "why": "blocked", "retry": rid}
        if observation == "incarnation_replaced":
            return {"ok": False, "why": "no-terminal", "retry": None}
        if "turn_started" in stages:
            return {"ok": True, "started": True}
        if provider in ("old-host", "unsupported") or observation == "unsupported":
            return {"ok": True, "started": False}  # 老版本看不到有没有开始；收下了就算送到
        # 收下了、但没看到开始：回车可能被吞了。带编号重发确认（orca 会重放回执，不会再发一遍）
        return {"ok": False, "why": "busy", "retry": rid}

    def wait_idle(self, handle, timeout_ms):
        """返回 {"ok": True, "idle": 布尔, "exited": 布尔[, "blocked": 原因词]} 或 {"ok": False, "why": …}。"""
        env = self.call(["terminal", "wait", "--terminal", handle, "--for", "tui-idle", "--timeout-ms", str(int(timeout_ms))],
                        timeout=timeout_ms / 1000 + 30)
        if not env.get("ok"):
            err = env.get("error") or {}
            if str(err.get("code") or "").lower() == "timeout" or str(err.get("message") or "").strip().lower() == "timeout":
                # 等到时间了智能体还没空下来：orca 的服务端这时抛的是 Error("timeout")（orcad 0.1.0 的 terminalWait），
                # 不是连不上。以前这里归成 unreachable，智能体干活超过 60 秒，微信里就出现「后端暂时不可用」「后端恢复了」
                return {"ok": True, "idle": False, "exited": False}
            return {"ok": False, "why": self.why(env)}
        w = (env.get("result") or {}).get("wait") or {}
        out = {"ok": True, "idle": w.get("satisfied") is True, "exited": w.get("status") == "exited"}
        reason = w.get("blockedReason")
        if not out["idle"] and isinstance(reason, str) and BLOCKED_RE.fullmatch(reason):
            # 智能体停在要人确认的地方（权限、要不要执行命令、信任目录……）。orca 这时**马上**返回，不等到超时
            # （orca 0.1.0 的 waitForTerminal：有 blockedReason 就返回）。以前微信桥不认这个字段，当成「还在忙」接着等：
            # 一直调 orca，微信里只有「已开始处理」，再也没有下文（2026-11-18 真机 Codex「已开始处理」后没答复，按代码推断的一个原因）
            out["blocked"] = reason
        return out

    def screen(self, handle):
        """当前画面的行。返回 (行列表, 失败原因)。读不到画面（source 不是 screen）也当失败：累积输出会把重绘叠成碎片。"""
        env = self.call(["terminal", "read", "--terminal", handle, "--screen"])
        if not env.get("ok"):
            return None, self.why(env)
        term = (env.get("result") or {}).get("terminal") or {}
        if term.get("status") == "exited":
            return None, "no-terminal"
        if term.get("source") not in (None, "screen"):
            return None, "unreachable"
        tail = term.get("tail") or []
        return [l if isinstance(l, str) else "" for l in tail], None

    def keys(self, handle, data):
        """原样写进终端（不加回车），例如 Esc 打断。"""
        env = self.call(["terminal", "send", "--terminal", handle, "--text", data])
        return bool(env.get("ok") and ((env.get("result") or {}).get("send") or {}).get("accepted"))


# ---------- 模型和推理强度（管理员 2026-11-18） ----------

MODEL_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}\Z")
# Codex 的 max、ultra：codex-cli 0.167.1 的强度有 minimal low medium high xhigh max ultra，账号的模型清单里
# gpt-6.2-astra 等支持 low…ultra（2026-11-18 开发机 ~/.codex/models_cache.json）
EFFORTS = {"claude": ("low", "medium", "high", "xhigh", "max"),
           "codex": ("minimal", "low", "medium", "high", "xhigh", "max", "ultra")}


def norm_model(model):
    """模型名一律小写。Codex、Claude 的模型名都是小写的；界面上显示的「GPT-6.2-Astra」照抄过来，
    Codex 会说「The 'gpt-6.2-Astra' model is not supported」（2026-11-18 真机：/模型 gpt-6.2-Astra high）。"""
    return model.lower() if isinstance(model, str) else model


def agent_command(agent, model=None, effort=None):
    """启动智能体的命令。claude：--model、--effort；codex：-m、-c model_reasoning_effort=…。不合法的模型、强度不带上。"""
    model = norm_model(model) if isinstance(model, str) and MODEL_RE.fullmatch(model) else None
    effort = effort.lower() if isinstance(effort, str) else None
    effort = effort if effort in EFFORTS.get(agent, ()) else None
    if agent == "codex":
        parts = ["codex"] + (["-m", model] if model else []) + (["-c", "model_reasoning_effort=" + effort] if effort else [])
    else:
        parts = [agent] + (["--model", model] if model else []) + (["--effort", effort] if effort else [])
    return " ".join(parts)


# 智能体说模型用不了（模型名写错、这个账号不能用）。真机 Codex：「■ The 'gpt-6.2-Astra' model is not supported when using
# Codex with a ChatGPT account.」；Claude Code：「There's an issue with the selected model (…). It may not exist or you may
# not have access to it.」。只看短的答复：长答复里谈到模型的多半是在讲别的事
MODEL_TROUBLE_RE = re.compile(
    r"\bmodel\b[^\n]{0,120}?\b(is not supported|isn't supported|not supported when|does not exist|doesn't exist|"
    r"may not exist|not found|is not available|isn't available|do not have access|don't have access)"
    r"|\bmodel_not_found\b|\bunknown model\b|\binvalid model\b|issue with the selected model", re.I)
MODEL_TROUBLE_MAX = 600


def model_trouble(text):
    return isinstance(text, str) and len(text) <= MODEL_TROUBLE_MAX and bool(MODEL_TROUBLE_RE.search(text))


def command_model(command):
    """启动命令里指定的模型（claude --model X、codex -m X），没指定是 None。"""
    parts = (command or "").split()
    for flag in ("--model", "-m"):
        if flag in parts:
            i = parts.index(flag)
            if i + 1 < len(parts):
                return parts[i + 1]
    return None
