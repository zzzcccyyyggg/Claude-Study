"""后端层：调度层要的 submit / collect / interrupt / probe，用 orca 命令行实现（设计 23 第九节、第 3.3 节第 6、8、9 步，
设计 24 D3-6）。

目标表（config.json 的 targets，每个目标一项）：
    environment  orca environment add 时起的名字（就是目标工作区的编号，例如 "ws01"，orcalink pair 起的）
    mode         "own"（默认）：微信桥自己开一个专用终端、记住编号；"attach"：按标题找已经在跑的终端
    command      own：在新终端里运行的命令，默认 "claude" / "codex"，只来自配置，微信里的话绝不进来
    title        own：新终端的标题，要中性（不含 wxbridge、微信），默认 "ext-claude"
    worktree     own：在哪个工作树里开（orca 的 --worktree 选择器，例如 "path:/home/ws01"），没写就不开；
                 attach：可选，只在这个工作树里找
    terminal     attach：终端标题里要包含的字（大小写不敏感），例如 "claude"
    agent        "claude" | "codex"：核对画面、读画面时用哪一套界面（screen_diff）
    interrupt    /停 时原样写进终端的按键，默认 Esc（Claude Code、Codex 都是 Esc 打断；Ctrl+C 连按两次会退出 Claude Code）

**每次发之前都核对画面**（设计 24 D3-6 第 5 条）：终端最后 15 行里要有这个智能体界面的特征，才把微信里的话敲进去。
没有就不发：普通命令行（Claude Code 退出后留下的，或目录名里带 claude 的）不会把微信里的话当命令执行；停在信任目录、
权限确认上的，回「要你在 Orca 里处理」；刚开出来还在启动的，最多等 90 秒。带回执编号的重发（orca 重放回执，不会再发一遍）不核对。

own 模式记在 ~/.wxbridge/agents.json（0600）：{目标: {"handle", "createdAt", "lastTry"}}。记着的终端还在就用它，标题怎么变都不管；
不在了才开新的；同一个目标 10 分钟内最多开一次（出错时不会一直开）。记着的终端画面不像智能体时**不会**自动重新开
（可能是管理员有意退出的），只提示。微信桥不关、不重启任何终端。
"""
import re
import time

from . import attach, screen_diff
from .orca_client import HANDLE_RE, OrcaClient

IDLE_BEFORE_SEND_MS = 3000     # 发之前看一眼是不是空闲
WAIT_CHUNK_MS = 60_000         # 等答复时每次等多久（每次回来都报一次已等的时间，调度层决定要不要说「还在处理」）
MIN_TURN_SECS = 30             # 空闲了但画面上还没有新内容：可能还没开始，最多再等这么久
START_WAIT_SECS = 90           # 刚开出来的终端，最多等它起来这么久
START_POLL_SECS = 2            # 等的时候每隔多久读一次画面
STARTUP_ANSWERS = 3             # 刚开的终端里替你回答启动时的确认（信任目录、跳过更新），最多几回
CREATE_GAP_SECS = 600          # 同一个目标两次开终端之间至少隔这么久
BLOCKED_POLL_SECS = 10         # 等答复时智能体停在确认提示上：隔这么久再看一次


class OrcaBackend:
    def __init__(self, targets, client_factory=OrcaClient, clock=time.monotonic, sleep=time.sleep, store=None, wall=time.time):
        self.targets = targets
        self.clock, self.sleep, self.wall = clock, sleep, wall
        self.store = store
        self.clients = {}
        self.handles = {}
        self.factory = client_factory
        self.agents = self._load_agents()

    # ---------- 记住的终端（agents.json） ----------

    def _load_agents(self):
        data = self.store.load("agents.json", default={}) if self.store else {}
        out = {}
        if isinstance(data, dict):
            for target, item in data.items():
                if target in self.targets and isinstance(item, dict):
                    handle = item.get("handle")
                    out[target] = {
                        "handle": handle if isinstance(handle, str) and HANDLE_RE.fullmatch(handle) else None,
                        "createdAt": item.get("createdAt") if isinstance(item.get("createdAt"), (int, float)) else 0,
                        "lastTry": item.get("lastTry") if isinstance(item.get("lastTry"), (int, float)) else 0,
                    }
                    # /模型 之后、新终端还没开出来：重启也不能把标题相同的旧会话再认领回来
                    if item.get("replace") is True:
                        out[target]["replace"] = True
        return out

    def _save_agents(self):
        if self.store:
            self.store.save("agents.json", data=self.agents)

    def _remember(self, target, handle, created=None):
        old = self.agents.get(target, {})
        self.agents[target] = {"handle": handle, "createdAt": created if created is not None else self.wall(),
                               "lastTry": old.get("lastTry") or 0}
        self._save_agents()

    def _mode(self, target):
        return self.targets[target].get("mode", "own")

    def _client(self, target):
        env = self.targets[target]["environment"]
        if env not in self.clients:
            self.clients[env] = self.factory(env)
        return self.clients[env]

    # ---------- 找终端 ----------

    def _handle(self, target, fresh=False):
        """attach：按标题找终端，记住句柄；fresh 时重新找（终端换过了）。返回 (句柄, 失败原因)。"""
        if not fresh and target in self.handles:
            return self.handles[target], None
        spec = self.targets[target]
        found, why = self._client(target).terminals(spec.get("worktree"))
        if found is None:
            return None, why
        want = (spec.get("terminal") or target).lower()
        hits = [t for t in found if want in t["title"].lower() and t["connected"]]
        if len(hits) != 1:
            # 0 个是没在跑；多于 1 个就分不清该发给谁，宁可不发
            self.handles.pop(target, None)
            return None, "no-terminal"
        self.handles[target] = hits[0]["handle"]
        return hits[0]["handle"], None

    def _own(self, target, create):
        """own：返回 (句柄, 失败原因, 是不是刚开出来的)。create=False 时只找记着的，不开新的（/停、/列表用）。"""
        spec = self.targets[target]
        c = self._client(target)
        found, why = c.terminals(None)
        if found is None:
            return None, why, False
        live = {t["handle"]: t for t in found if t["connected"]}
        mine = self.agents.get(target, {}).get("handle")
        if mine and mine in live:
            self.handles[target] = mine
            return mine, None, False
        self.handles.pop(target, None)
        if not create:
            return None, "no-terminal", False
        title = spec.get("title") or "ext-" + target
        # 记录丢了、但已经有一个用我们的标题开出来的终端：认领它，不再多开一个。
        # /模型 刚换过命令时不认领：标题相同的那个是旧模型和旧对话
        if not self.agents.get(target, {}).get("replace"):
            hits = [h for h, t in live.items() if t["title"] == title]
            if len(hits) == 1:
                self._remember(target, hits[0])
                self.handles[target] = hits[0]
                return hits[0], None, False
            if len(hits) > 1:
                return None, "no-terminal", False
        worktree = spec.get("worktree")
        if not worktree:
            return None, "no-worktree", False
        now = self.wall()
        last = self.agents.get(target, {}).get("lastTry") or 0
        if last and now - last < CREATE_GAP_SECS:
            return None, "launch-failed", False
        old = self.agents.get(target, {})
        self.agents[target] = {"handle": None, "createdAt": old.get("createdAt") or 0, "lastTry": now}
        if old.get("replace"):
            self.agents[target]["replace"] = True  # 这一次没开出来：下次仍要开新的，不能认领旧会话
        self._save_agents()
        made = c.create(worktree, title, spec.get("command") or target)
        if not made["ok"]:
            return None, ("unreachable" if made["why"] == "unreachable" else "launch-failed"), False
        handle = made.get("handle")
        if not handle:
            again, why = c.terminals(None)
            same = [t["handle"] for t in (again or []) if t["connected"] and t["title"] == title and t["handle"] not in live]
            handle = same[0] if len(same) == 1 else None
        if not handle:
            return None, "launch-failed", False
        self._remember(target, handle, created=now)
        self.handles[target] = handle
        return handle, None, True

    def _starting(self, target):
        created = self.agents.get(target, {}).get("createdAt") or 0
        return bool(created) and self.wall() - created < START_WAIT_SECS

    def _wait_ready(self, c, handle, agent):
        """刚开出来的终端：每 2 秒读一次画面，等到出现智能体的界面。返回 (画面, 失败原因)。"""
        start = self.clock()
        answered = 0
        while self.clock() - start < START_WAIT_SECS:
            self.sleep(START_POLL_SECS)
            lines, why = c.screen(handle)
            if lines is None:
                return None, why
            if screen_diff.looks_like_agent(agent, lines):
                return lines, None
            keys = screen_diff.startup_answer(lines) if answered < STARTUP_ANSWERS else None
            if keys:
                # 微信桥自己开的终端停在「信任这个目录吗」「跳过权限模式」「有新版本」上（管理员 2026-11-17：开新会话不要再弹确认；
                # 2026-12-01：跳过权限的警告也替你同意）：替你选「信任」「同意」「跳过」。只在自己开的终端里做（attach 模式不进这里），每次最多 STARTUP_ANSWERS 回
                answered += 1
                c.keys(handle, keys)
                continue
            if screen_diff.asks_human(lines):
                return None, "blocked"
        return None, "starting"

    # ---------- 调度层要的 ----------

    def submit(self, target, text, retry=None):
        c = self._client(target)
        agent = self.targets[target].get("agent", "claude")
        # Codex：路径前的 @ 会弹出提及列表、吃掉回车（attach.for_agent）。重发时同一句话改出来也一样，回执编号对得上
        text = attach.for_agent(agent, text)
        if self._mode(target) == "own":
            h, why, fresh = self._own(target, create=not retry)
        else:
            (h, why), fresh = self._handle(target), False
        if h is None:
            return {"ok": False, "why": why, "retry": None}
        before, why = c.screen(h)
        if before is None and why == "no-terminal" and self._mode(target) == "attach":
            h, why = self._handle(target, fresh=True)
            if h is None:
                return {"ok": False, "why": why, "retry": None}
            before, why = c.screen(h)
        if before is None:
            return {"ok": False, "why": why, "retry": None}
        if not retry and not screen_diff.looks_like_agent(agent, before):
            # 不像智能体的界面：不往里敲（普通命令行会把微信里的话当命令执行）
            own = self._mode(target) == "own"
            own_new = own and (fresh or self._starting(target))
            # 自己开的终端停在启动时的「信任这个目录吗」「跳过权限模式」「有新版本」上：不管开了多久都替你选。以前只认开出来 90 秒内的，
            # 刚开时读不到画面、启动慢、先有别的确认被人在 Orca 里点掉，一过 90 秒就一直停在信任确认上等人
            # （2026-12-01 管理员：微信开出来的智能体被信任确认挡住）。这几种画面只在智能体启动时出现，不是别的确认
            startup = own and screen_diff.startup_answer(before) is not None
            if screen_diff.asks_human(before) and not startup:
                return {"ok": False, "why": "blocked", "retry": None}
            if own_new or startup:
                before, why = self._wait_ready(c, h, agent)
                if before is None:
                    return {"ok": False, "why": why, "retry": None}
            else:
                return {"ok": False, "why": "not-agent", "retry": None}
        if not retry:
            idle = c.wait_idle(h, IDLE_BEFORE_SEND_MS)
            if not idle["ok"]:
                return {"ok": False, "why": idle["why"], "retry": None}
            if not idle["idle"]:
                return {"ok": False, "why": "busy", "retry": None}
        r = c.send(h, text, retry=retry)
        if r["ok"]:
            return {"ok": True, "started": r["started"], "before": {"handle": h, "lines": before, "text": text}}
        if r["why"] == "no-terminal":
            self.handles.pop(target, None)
        return r

    def collect(self, target, before, still):
        c = self._client(target)
        before = before or {}
        h = before.get("handle") or self.handles.get(target)
        if not h:
            return {"ok": False, "why": "no-terminal"}
        start = self.clock()
        while True:
            w = c.wait_idle(h, WAIT_CHUNK_MS)
            if not w["ok"] and w["why"] == "unreachable":
                # 等的这一下失败了，不一定是连不上：orca 等到时间时报的错也可能被归到这里。马上读一次画面——读得到就是 orca 好好的、
                # 智能体还在干活，接着等，不去跟你说「暂时不可用」；读不到才真是连不上
                lines, _ = c.screen(h)
                if lines is not None:
                    still(self.clock() - start)
                    continue
            if not w["ok"]:
                return {"ok": False, "why": w["why"]}
            if w["exited"]:
                return {"ok": False, "why": "no-terminal"}
            elapsed = self.clock() - start
            if not w["idle"]:
                if w.get("blocked"):
                    # 停在要人确认的地方：告诉你（调度层只说一次），隔一会儿再看；orca 这时马上返回，不能一直调
                    still(elapsed, blocked=w["blocked"])
                    self.sleep(BLOCKED_POLL_SECS)
                    continue
                still(elapsed)
                continue
            after, why = c.screen(h)
            if after is None:
                return {"ok": False, "why": why}
            text = screen_diff.extract(before.get("lines") or [], after, before.get("text") or "",
                                       self.targets[target].get("agent", "default"))
            if not text and elapsed < MIN_TURN_SECS:
                self.sleep(3)  # 空闲、可画面上还没有答复：多半还没开始，再等等
                continue
            return {"ok": True, "text": text}

    def relaunch(self, target, command):
        """换模型或强度（/模型）：记下新的启动命令，关掉这个目标现在的终端、忘掉它，下一条消息按新命令开一个新的。
        返回旧终端关没关掉（没有旧终端也算关掉了）。"""
        spec = self.targets[target]
        spec["command"] = command
        handle = self.agents.get(target, {}).get("handle") or self.handles.get(target)
        closed = True
        if handle and self._mode(target) == "own":
            closed = self._client(target).close(handle)
        self.handles.pop(target, None)
        # replace：下次不要按标题认领还开着的旧会话。lastTry 清掉，不受「10 分钟内只开一次」限制
        self.agents[target] = {"handle": None, "createdAt": 0, "lastTry": 0, "replace": True}
        self._save_agents()
        return closed

    def command_of(self, target):
        return self.targets[target].get("command") or target

    def _find(self, target):
        """/停、/列表用：只找已经有的终端，不开新的。"""
        if self._mode(target) == "own":
            h, why, _ = self._own(target, create=False)
            return h, why
        return self._handle(target, fresh=True)

    def interrupt(self, target):
        h, _ = self._find(target) if self._mode(target) == "own" else self._handle(target)
        if h is None:
            return False
        return self._client(target).keys(h, self.targets[target].get("interrupt", "\x1b"))

    def probe(self, target):
        h, why = self._find(target)
        if h is None:
            return "down" if why in ("no-terminal", "no-worktree") else "unknown"
        w = self._client(target).wait_idle(h, 1)
        if not w["ok"]:
            return "unknown" if w["why"] == "unreachable" else "down"
        return "idle" if w["idle"] else "busy"
