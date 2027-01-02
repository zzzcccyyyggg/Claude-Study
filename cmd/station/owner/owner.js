"use strict";

// All state belongs to this reconstruction's disposable operator panel. It
// deliberately has no access to settings of a station assigned to a workspace.
(() => {
  const $ = id => document.getElementById(id);
  const on = (id, fn) => $(id).addEventListener("click", fn);
  const text = (id, value) => {
    const t = String(value ?? "");
    if ($(id).textContent !== t) $(id).textContent = t;
  };
  const caption = (id, value) => { $(id).querySelector("span").textContent = value; };
  const show = (id, visible) => { $(id).hidden = !visible; };
  const element = (name, cls, value) => {
    const n = document.createElement(name);
    if (cls) n.className = cls;
    if (value !== undefined) n.textContent = value;
    return n;
  };
  const gb = mb => Number((mb / 1024).toFixed(2));
  const size = bytes => Number((bytes / 1073741824).toFixed(2)) + " GB";
  const labels = { task: "固定任务", script: "受控程序", native: "原生运行" };
  const states = { off: "已关机", starting: "正在开机", configuring: "正在准备", running: "运行中", stopping: "正在关机", error: "开机失败" };
  const layers = { preparing: "正在准备", missing: "未安装", ready: "已准备", attached: "已启用", downloading: "正在准备", error: "准备失败" };
  const mainDialog = $("config");
  const confirmation = $("confirm");
  let state, config, tab = "performance", busy = false, revision = 0, pollTimer, view = 0;
  let toolsKey = 0, timer, dismissed = "", installSent = "", logKey, disconnectedAtRead = false;
  const mac = () => state?.platform === "darwin";
  const enableFromCard = () => state.supported.includes("native") && !state.settings.tiers.includes("native") &&
    ["off", "error"].includes(state.vm_state);
  const isRunning = () => state?.vm_state === "running";
  const changing = () => ["starting", "configuring", "stopping"].includes(state?.vm_state);
  const cpuCores = () => Math.max(1, Math.floor(state.limits.cpu_percent * state.cpu_count / 100));
  const inUse = () => Boolean(state?.activity.length || state?.vm_jobs);
  const vmPresent = () => Boolean(isRunning() || changing() || state?.vm_memory_mb > 0);

  function toast(message, error = false) {
    const el = $("toast");
    clearTimeout(timer);
    el.dataset.error = String(error);
    el.textContent = message;
    if (el.showPopover) { if (!el.matches(":popover-open")) el.showPopover(); }
    else el.classList.add("fallback");
    timer = setTimeout(() => {
      el.hidePopover?.();
      el.classList.remove("fallback");
      el.textContent = "";
    }, error ? 6500 : 3400);
  }

  function ask(title, lines, action, dangerous = false) {
    text("question", title);
    text("reason", lines);
    text("yes", action);
    $("yes").classList.toggle("danger", dangerous);
    return new Promise(resolve => {
      confirmation.returnValue = "";
      confirmation.addEventListener("close", () => resolve(confirmation.returnValue === "yes"), { once: true });
      confirmation.showModal();
      $("no").focus();
    });
  }
  on("no", () => confirmation.close());
  on("yes", () => confirmation.close("yes"));

  // Never send browser-provided filenames, pair data, credentials or an
  // arbitrary URL. All call sites below use literal relative paths.
  async function request(path, body) {
    const signal = new AbortController();
    const timeout = setTimeout(() => signal.abort(), 10000);
    try {
      const params = { method: "GET", credentials: "omit", cache: "no-store", redirect: "error", mode: "same-origin", signal: signal.signal };
      if (body !== undefined) {
        params.method = "POST";
        params.headers = { "Content-Type": "application/json", "X-Study-Owner": "1" };
        params.body = JSON.stringify(body);
      }
      const response = await fetch(path, params);
      const raw = await response.text();
      if (!response.ok) {
        const problem = new Error(raw.trim() || "请求失败，请重新读取。");
        problem.confirmStop = response.status === 409 && response.headers.get("X-VM-Confirm") === "required";
        throw problem;
      }
      if (response.status === 204) return;
      return JSON.parse(raw);
    } catch (error) {
      if (error.name === "AbortError") throw new Error("本机服务响应超时，请重新读取后核实。");
      if (error instanceof TypeError) throw new Error("无法连接本机演示，请检查启动窗口是否仍然打开。");
      throw error;
    } finally {
      clearTimeout(timeout);
    }
  }

  function schedule() {
    clearTimeout(pollTimer);
    if (busy || document.hidden) return;
    const quick = changing() || state?.pair?.pending || inUse() || $("reply").hidden === false;
    pollTimer = setTimeout(poll, quick ? 1000 : 2000);
  }

  function accept(s) {
    if (!s?.settings || !s.status || !s.limits || !s.folder || !Array.isArray(s.activity)) {
      throw new Error("设置数据不完整，请重新读取。");
    }
    state = s;
    disconnectedAtRead = false;
    show("fault", false);
    render();
  }

  async function poll() {
    if (busy || document.hidden) return;
    const turn = ++revision;
    try {
      const s = await request("api/state");
      if (turn !== revision) return;
      accept(s);
      if (mainDialog.open) await readConfig(turn);
    } catch (err) {
      if (turn !== revision) return;
      disconnectedAtRead = true;
      text("faultText", err.message);
      show("fault", true);
      $("hero").dataset.tone = "bad";
      text("statusTitle", "暂时无法读取");
      text("statusCaption", state ? "页面保留上次读取的设置，恢复前暂不能操作。" : "请检查本机演示服务。");
      lockControls();
    } finally {
      if (turn === revision) schedule();
    }
  }

  function lockControls() {
    for (const id of ["cards", "hero"]) $(id).inert = disconnectedAtRead;
    document.querySelector(".updates").inert = disconnectedAtRead;
    document.querySelector(".dialogBody").inert = disconnectedAtRead;
    $("restart").disabled = disconnectedAtRead;
    if (disconnectedAtRead) $("configPower").disabled = true;
    document.body.classList.toggle("saving", busy);
  }

  // Invalidate outstanding reads before prompting, and never automatically
  // re-submit a write if the response is lost or the operator cancels it.
  async function change(work) {
    if (!state || busy || disconnectedAtRead) return false;
    busy = true;
    ++revision;
    ++toolsKey;
    clearTimeout(pollTimer);
    lockControls();
    let success = false;
    try {
      success = await work() !== false;
    } catch (err) {
      toast(err.message, true);
      if (mainDialog.open) text("configNote", err.message);
    } finally {
      busy = false;
      lockControls();
      render();
      if (mainDialog.open) drawConfig();
      if (!success) poll();
      else schedule();
    }
    return success;
  }
  document.addEventListener("click", e => {
    if (busy && !confirmation.contains(e.target)) {
      e.preventDefault();
      e.stopImmediatePropagation();
    }
  }, true);
  on("retry", poll);
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) clearTimeout(pollTimer);
    else poll();
  });

  function headline(s) {
    const st = s.status;
    if (s.pair?.pending) return ["wait", "正在切换服务器", "配对申请已提交，等待演示回执。"];
    if (s.settings.disconnected) return ["quiet", "已断开连接", "配对和本机偏好已保留，重连后需重新确认权限。"];
    if (!st.paired) return ["quiet", "尚未配对", "选择演示配对文件后，可以查看隔离区信息。"];
    if (!st.online) return ["wait", "暂未上线", st.problem || (st.account ? "已与新隔离区配对，尚未收到新站的在线回执。" : "正在等待服务器确认连接。")];
    if (s.settings.paused) return ["wait", "已暂停接收任务", "继续后将按保留的档位接收任务。"];
    if (inUse()) return ["ok", "正在处理任务", "请在活动记录中查看本次进度。"];
    if (!st.effective.length) {
      if (Date.now() - Date.parse(st.since) < 5000) return ["wait", "正在确认权限", "连接已建立，等待可用档位。"];
      return ["wait", "在线，暂无可用档位", "请核对勾选的档位和当前授权。"];
    }
    return ["ok", "在线，等待任务", (s.label || "演示隔离区") + "　·　" + st.effective.map(t => labels[t]).join("、")];
  }

  function renderTop() {
    const s = state, st = s.status, pending = s.pair?.pending, off = s.settings.disconnected;
    const [tone, title, captionText] = headline(s);
    $("hero").dataset.tone = tone;
    text("statusTitle", title);
    text("statusCaption", captionText);
    text("platform", (mac() ? "macOS" : "Windows") + " 演示");
    text("version", s.version ? "v" + s.version : "");
    $("auto").checked = !s.settings.update_disabled;
    $("awake").checked = !s.settings.allow_task_sleep;
    $("pauseStation").querySelector("use").setAttribute("href", s.settings.paused ? "#play" : "#pause");
    caption("pauseStation", s.settings.paused ? "继续" : "暂停");
    caption("connection", off ? "重连" : "断开");
    caption("pair", st.paired ? "换服务器" : "配对");
    for (const id of ["pauseStation", "awake", "auto"]) $(id).disabled = Boolean(pending);
    $("connection").disabled = !st.paired || Boolean(pending);
    $("pair").disabled = !s.can_switch || Boolean(pending);
    $("checkUpdate").disabled = !s.can_update || Boolean(pending);
    $("checkUpdate").title = s.update_state || "";
    const ready = s.update_ready;
    const update = ready || s.update_offer ? s.update_state : "";
    show("updateBanner", update && update !== dismissed);
    text("updateText", update);
    show("installUpdate", mac() && ready);
    $("installUpdate").disabled = inUse() || vmPresent() || Boolean(pending || off) || installSent === ready;
    text("installUpdate", ready && installSent === ready ? "已提交安装" : "现在安装");
    const waiting = Boolean(!pending && !off && st.paired && !st.online && !st.account);
    show("receipt", pending || waiting || s.pair?.msg);
    text("receiptText", pending ? "已选用内置的演示配对文件。" : waiting ? "此演示不连接外部服务器，请模拟一次服务器确认。" :
      s.pair?.ok ? "已配对到" + (s.label || "演示隔离区") + "。重新启动演示进程可恢复原来的在线样例。" : s.pair?.msg);
    show("reply", pending || waiting);
    text("reply", pending ? "模拟配对完成" : "模拟重连确认");
  }

  function render() {
    lockControls();
    show("cards", true);
    renderTop();
    const s = state, st = s.status;
    text("effective", st.effective.length + " 项生效");
    for (const id of Object.keys(labels)) {
      const box = $(id), tier = box.closest(".tier");
      const ok = s.supported.includes(id), active = st.effective.includes(id);
      box.disabled = !ok || Boolean(s.pair?.pending);
      box.checked = s.settings.tiers.includes(id);
      tier.dataset.active = String(active);
      const status = !ok ? "此演示不支持" : active ? "已生效" : !box.checked ? "已关闭" :
        !st.online ? "未连接" : s.settings.paused ? "暂停中" : "未获授权";
      tier.querySelector("em").textContent = status;
    }
    const native = s.supported.includes("native"), on = st.effective.includes("native");
    show("sharing", native && (!mac() || s.settings.tiers.includes("native")));
    $("web").checked = Boolean(s.settings.vm_web_sharing);
    $("web").disabled = !native || Boolean(s.pair?.pending);
    const running = isRunning(), starting = ["starting", "configuring"].includes(s.vm_state);
    $("vmBox").dataset.running = String(running);
    const enable = enableFromCard();
    const detail = enable ? "开启原生运行后可用" : !st.online ? "连接后才能开机" :
      s.settings.paused ? "暂停期间不能开机" : !on ? "原生运行尚未获授权" :
      s.limits.memory_mb < 1536 ? "总上限至少需 1.5 GB" :
      running ? (s.vm_jobs ? s.vm_jobs + " 个任务运行中" : "已就绪") :
      changing() ? "请稍候" : s.vm_state === "error" ? "请检查虚拟机配置" : "按保存的配置开机";
    text("vmState", enable ? "未启用" : !st.online && !running ? "未连接" : states[s.vm_state] || "状态未知");
    text("vmDetail", detail);
    text("desktop", (layers[s.vm_desktop] || "查看设置") + " ›");
    $("powerVM").disabled = Boolean(s.pair?.pending) || s.vm_state === "stopping" ||
      (!enable && !running && !starting && (!on || s.limits.memory_mb < 1536));
    caption("powerVM", enable ? "启用原生运行" : running ? "关机" : starting ? "取消开机" : s.vm_state === "stopping" ? "关机中" :
      s.vm_state === "error" ? "重新开机" : "开机");
    limits.jobs.update(s.limits.max_jobs, 1, s.jobs_max, "最多 " + s.jobs_max + " 个");
    limits.cpu.update(cpuCores(), Math.max(1, Math.floor(s.cpu_count / 10)), s.cpu_count, "共 " + s.cpu_count + " 核");
    limits.memory.update(gb(s.limits.memory_mb), .5, gb(s.memory_max_mb), "最多 " + gb(s.memory_max_mb) + " GB");
    const f = s.folder;
    text("usage", (f.known ? "已用 " + size(f.used) : "用量未知") +
      (Number.isFinite(f.free) ? "　·　所在磁盘可用 " + size(f.free) : ""));
    show("folderMeter", f.known && f.limit > 0);
    if (f.known && f.limit > 0) {
      $("folderMeter").max = f.limit;
      $("folderMeter").value = f.used;
    }
    show("folderPath", f.path);
    $("folderPath").querySelector("samp").textContent = f.path || "";
    folderInput.update(s.limits.folder_gb, 1, 100000);
    const lines = [...s.activity.map(a => [a.name, a.state, a.total ? (a.done || 0) + "/" + a.total : ""].filter(Boolean).join(" · ")), ...(s.log || [])];
    const key = JSON.stringify(lines);
    if (logKey !== key) {
      logKey = key;
      $("log").replaceChildren(...lines.map(line => element("li", "", line)));
      show("emptyLog", !lines.length);
      show("copyLog", lines.length);
    }
  }

  function preferences() {
    const s = state.settings, l = state.limits;
    return { tiers: s.tiers.filter(t => state.supported.includes(t)), paused: Boolean(s.paused), update_disabled: Boolean(s.update_disabled),
      max_jobs: l.max_jobs, cpu_percent: l.cpu_percent, memory_mb: l.memory_mb, folder_gb: l.folder_gb };
  }

  async function save(fields, message) {
    return change(async () => {
      const body = { ...preferences(), ...fields };
      const disabled = state.settings.tiers.filter(t => !body.tiers.includes(t));
      if (fields.paused && (inUse() || vmPresent()) && !await ask("暂停接收任务？", "正在运行的任务会中断，已开机的虚拟机也会关闭。原来的档位选择会保留。", "暂停", true)) return false;
      const interrupted = disabled.includes("native") && vmPresent() || state.activity.some(a => disabled.includes(a.kind));
      if (disabled.length && interrupted && !await ask("关闭" + labels[disabled[0]] + "？", disabled.includes("native") ?
        "相关任务会中断，已开机的虚拟机将关闭。" : "这一档正在处理的任务会中断。", "关闭", true)) return false;
      if (fields.memory_mb && state.vm_memory_mb && fields.memory_mb < state.vm_memory_mb + 512 &&
          !await ask("降低内存上限？", "运行中的客机和虚拟机程序需要 " + gb(state.vm_memory_mb + 512) +
            " GB。保存后会同时关机。", "保存并关机", true)) return false;
      const checkOffer = fields.update_disabled === false && state.update_offer;
      accept(await request("api/settings", body));
      if (checkOffer && state.can_update) {
        dismissed = "";
        const result = await request("api/update/check", {});
        accept(await request("api/state"));
        toast(result.message || state.update_state, !result.ok);
      } else toast(message || "设置已保存");
      return true;
    });
  }

  for (const id of Object.keys(labels)) {
    $(id).addEventListener("change", () => {
      if (busy) return render();
      const tiers = preferences().tiers.filter(kind => kind !== id);
      if ($(id).checked) tiers.push(id);
      save({ tiers });
    });
  }
  for (const [id, field, invert] of [["auto", "update_disabled", true], ["awake", "allow_task_sleep", true], ["web", "vm_web_sharing", false]]) {
    $(id).addEventListener("change", () => {
      if (busy) return render();
      save({ [field]: invert ? !$(id).checked : $(id).checked });
    });
  }
  on("pauseStation", () => save({ paused: !state.settings.paused }, state.settings.paused ? "已继续接收任务" : "已暂停"));
  on("connection", () => change(async () => {
    const off = !state.settings.disconnected;
    if (off && !await ask("断开算力站？", "会停止当前任务并清除临时授权。本机偏好和配对信息会保留。", "断开", true)) return false;
    accept(await request("api/connection", { disconnected: off }));
    toast(off ? "已断开" : "已请求重连，请等待确认");
  }));
  on("reply", () => change(async () => {
    const pair = state.pair?.pending;
    accept(await request(pair ? "demo/paired" : "demo/reconnect", {}));
    if (pair && !state.pair?.ok) toast(state.pair?.msg || "配对未完成", true);
    else toast(pair ? "配对已完成，等待上线" : "重连已确认");
  }));
  on("pair", () => change(async () => {
    const info = await request("api/pair", { apply: false });
    if (!await ask("切换到" + (info.label || info.zone) + "？",
        "内置样例　" + info.zone + "\n有效期　" + (info.forever ? "长期" : info.expires) +
        "\n\n完成后会清除原站的临时权限。新站未提供在线回执，可重启本地演示恢复初始状态。", "提交配对")) return false;
    await request("api/pair", { apply: true });
    accept(await request("api/state"));
  }));

  // Sliders commit on release. Keyboard and numeric input share validation,
  // and dirty values survive status polls and unrelated preference changes.
  function slider(parent, id, title, unit, step, commit) {
    const row = element("div", "limit");
    const label = element("label", "", title), hint = element("small");
    const range = element("input"), input = element("input"), meter = element("progress");
    const field = element("label", "field"), track = element("div", "track");
    range.type = "range";
    input.type = "number";
    input.required = true;
    input.id = id + "Limit";
    range.id = id + "Range";
    label.htmlFor = input.id;
    label.append(hint);
    field.append(input, element("span", "", unit));
    input.inputMode = step === 1 ? "numeric" : "decimal";
    for (const box of [range, input]) {
      box.step = box === input && step < 1 ? "any" : String(step);
      box.setAttribute("aria-label", title + "（" + unit + "）");
    }
    meter.setAttribute("aria-hidden", "true");
    track.append(meter, range);
    row.append(label, field, track);
    $(parent).append(row);
    let value, dirty = false;
    const draw = () => {
      meter.max = Math.max(1, Number(range.max) - Number(range.min));
      meter.value = Number(range.value) - Number(range.min);
    };
    const restore = () => {
      dirty = false;
      if (value == null) return;
      input.value = String(value);
      range.value = input.value;
      draw();
    };
    async function submit() {
      if (!dirty) return;
      const next = input.valueAsNumber;
      if (busy || next === value) return restore();
      if (!input.checkValidity() || (id === "guest" && !Number.isInteger(next * 1024))) {
        const rule = id === "guest" ? "，精确到整 MB" : step === 1 ? "，只接受整数" : "";
        toast("请输入 " + input.min + " 至 " + input.max + " 之间的数值" + rule + "。", true);
        return restore();
      }
      await commit(next);
      restore();
    }
    range.addEventListener("input", () => { input.value = range.value; dirty = true; draw(); });
    input.addEventListener("input", () => {
      dirty = true;
      if (Number.isFinite(input.valueAsNumber)) range.value = input.value;
      draw();
    });
    range.addEventListener("change", submit);
    input.addEventListener("change", submit);
    input.addEventListener("keydown", e => {
      if (e.key === "Escape" || e.key === "Enter") {
        e.preventDefault();
        if (e.key === "Escape") restore();
        input.blur();
      }
    });
    input.addEventListener("wheel", () => input.blur(), { passive: true });
    return {
      restore,
      update(next, min, max, note) {
        value = next;
        if (hint.textContent !== note) hint.textContent = note;
        for (const el of [range, input]) {
          el.min = String(min);
          el.max = String(Math.max(min, id === "guest" && el === range ? Math.floor(max * 2) / 2 : max));
          el.disabled = max < min;
        }
        if (!dirty) restore();
        else draw();
      }
    };
  }

  const limits = {
    jobs: slider("limits", "jobs", "任务数", "个", 1, n => save({ max_jobs: n })),
    cpu: slider("limits", "cpu", "CPU", "核", 1, n => save({ cpu_percent: Math.min(100, Math.max(10, Math.ceil(100 * n / state.cpu_count))) })),
    memory: slider("limits", "memory", "内存", "GB", .5, n => save({ memory_mb: Math.round(n * 1024) })),
    vm: slider("vmRAM", "guest", "虚拟机内存", "GB", .5, n => patch({ memory_mb: Math.round(n * 1024) }))
  };

  // Folder and disk edits have their own explicit Save and Cancel controls.
  function edit(inputID, prefix, write) {
    const input = $(inputID);
    let value, dirty = false;
    function redraw() {
      if (!dirty) input.value = String(value);
      show(prefix + "Cancel", dirty);
      show(prefix + "Save", dirty);
    }
    function reset() { dirty = false; redraw(); }
    async function submit() {
      if (busy || !dirty) return;
      if (!input.checkValidity()) {
        toast("上限请填 " + input.min + " 至 " + input.max + " 之间的整数。", true);
        input.select();
        return;
      }
      if (await write(input.valueAsNumber)) reset();
    }
    input.addEventListener("input", () => { dirty = value !== input.valueAsNumber; redraw(); });
    input.addEventListener("keydown", e => {
      if (e.key === "Escape" || e.key === "Enter") {
        e.preventDefault();
        if (e.key === "Escape") { reset(); input.blur(); }
        else submit();
      }
    });
    input.addEventListener("wheel", () => input.blur(), { passive: true });
    on(prefix + "Cancel", reset);
    on(prefix + "Save", submit);
    return {
      reset,
      update(next, min, max, canWrite = true) {
        value = next;
        input.min = String(min);
        input.max = String(Math.max(min, max));
        input.disabled = !canWrite || max < min;
        $(prefix + "Save").disabled = input.disabled;
        redraw();
      }
    };
  }
  const folderInput = edit("folderLimit", "folder", n => save({ folder_gb: n }, "文件夹上限已保存"));
  const diskInput = edit("disk", "disk", n => patch({ disk_gb: n }));

  async function copy(value) {
    if (!value) return;
    try {
      await navigator.clipboard.writeText(value);
      toast("已复制");
    } catch {
      toast("浏览器未允许复制，请手动选择文字。", true);
    }
  }
  on("copyFolder", () => copy(state.folder.path));
  on("copyLog", () => copy(Array.from($("log").children, el => el.textContent).join("\n")));

  function power() {
    if (enableFromCard()) return save({ tiers: [...preferences().tiers, "native"] }, "已开启原生运行");
    return change(powerAction);
  }
  on("powerVM", power);
  on("configPower", power);
  async function powerAction() {
    const stopping = isRunning() || ["configuring", "starting"].includes(state.vm_state);
    const mayInterrupt = stopping && state.vm_jobs > 0;
    if (mayInterrupt && !await ask("关闭虚拟机？", "正在运行的虚拟机任务会中断。", "关机", true)) return false;
    try {
      accept(await request(stopping ? "api/vm/stop" : "api/vm/start", mayInterrupt ? { confirm: true } : {}));
    } catch (error) {
      if (!stopping || mayInterrupt || !error.confirmStop) throw error;
      if (!await ask("关闭虚拟机？", error.message, "关机", true)) return false;
      accept(await request("api/vm/stop", { confirm: true }));
    }
    if (mainDialog.open) await readConfig(revision);
    toast(states[state.vm_state] || "已提交操作");
  }

  // Platform, availability and readiness are separate observations. Windows
  // uses a native handoff that the local web example does not impersonate.
  on("checkUpdate", () => change(async () => {
    const result = await request("api/update/check", {});
    dismissed = "";
    accept(await request("api/state"));
    toast(result.message || state.update_state, !result.ok);
  }));
  on("dismissUpdate", () => { dismissed = state.update_state; show("updateBanner", false); });
  on("installUpdate", () => change(async () => {
    const version = state.update_ready;
    if (!mac() || !version || vmPresent() || inUse()) return false;
    if (!await ask("提交 " + version + " 的安装请求？", "本机只演示安装回执，不会更新电脑上的应用。", "提交")) return false;
    await request("api/install-update", { version });
    installSent = version;
    toast("已提交演示安装请求");
    accept(await request("api/state"));
  }));

  const tabs = [...mainDialog.querySelectorAll("[role=tab]")];
  function selectTab(id) {
    const previous = tab;
    tab = id;
    for (const t of tabs) {
      const current = t.getAttribute("aria-controls") === tab;
      t.setAttribute("aria-selected", String(current));
      t.tabIndex = current ? 0 : -1;
    }
    if (previous !== id) ++toolsKey;
    drawConfig();
    if (config && id === "tools") readTools();
  }

  function navigate(e, group) {
    const index = group.indexOf(e.target);
    if (index < 0 || busy) return;
    let next;
    if (e.key === "ArrowRight" || e.key === "ArrowDown") next = (index + 1) % group.length;
    else if (e.key === "ArrowLeft" || e.key === "ArrowUp") next = (index + group.length - 1) % group.length;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = group.length - 1;
    else return;
    e.preventDefault();
    group[next].focus();
    group[next].click();
  }
  for (const button of tabs) {
    button.addEventListener("click", () => selectTab(button.getAttribute("aria-controls")));
    button.addEventListener("keydown", e => navigate(e, tabs));
  }
  function options(id, key, entries) {
    const buttons = entries.map(([value, name]) => {
      const button = element("button", "", name);
      button.type = "button";
      button.setAttribute("role", "radio");
      button.addEventListener("click", () => {
        if (config && config[key] !== value) patch({ [key]: value });
      });
      $(id).append(button);
      return button;
    });
    $(id).addEventListener("keydown", e => navigate(e, buttons));
    return current => buttons.forEach((button, index) => {
      const selected = entries[index][0] === current;
      button.setAttribute("aria-checked", String(selected));
      button.tabIndex = selected ? 0 : -1;
    });
  }
  const renderIdle = options("idle", "idle_minutes", [[5,"5 分钟"], [10,"10 分钟"], [30,"30 分钟"], [60,"60 分钟"], [0,"从不"]]);
  const renderGeometry = options("geometry", "desktop_geometry", [["1600x900","1600 × 900"], ["1920x1080","1920 × 1080"], ["2560x1440","2560 × 1440"]]);
  const renderDPI = options("dpi", "desktop_dpi", [["96","100%"], ["120","125%"], ["144","150%"]]);

  function configure(id) {
    ++view;
    config = null;
    diskInput.reset();
    limits.vm.restore();
    text("configState", "正在读取…");
    text("configLoading", "正在读取配置…");
    text("configNote", "");
    text("verifyText", "只核对内置样例文件，不下载或替换系统文件。");
    $("toolList").replaceChildren();
    mainDialog.showModal();
    selectTab(id);
    tabs.find(t => t.getAttribute("aria-controls") === tab).focus();
    poll();
  }

  on("configure", () => configure("performance"));
  on("desktop", () => configure("screen"));
  on("closeConfig", () => mainDialog.close());
  on("reloadConfig", poll);
  mainDialog.addEventListener("cancel", e => { if (busy) e.preventDefault(); });
  mainDialog.addEventListener("close", () => { ++view; ++toolsKey; config = null; });

  async function readConfig(turn) {
    const v = view;
    try {
      const next = await request("api/vm/config");
      if (!mainDialog.open || turn !== revision || v !== view) return;
      const updateTools = tab === "tools" && (!config || next.state !== config.state || next.disk_token !== config.disk_token);
      config = next;
      drawConfig();
      if (updateTools) await readTools();
    } catch (err) {
      if (turn !== revision || v !== view) return;
      config = null;
      text("configLoading", err.message);
      text("configNote", "请重新读取配置。");
      drawConfig();
    }
  }

  function drawConfig() {
    for (const button of tabs) {
      const id = button.getAttribute("aria-controls");
      show(id, config && tab === id);
    }
    show("configLoading", !config);
    show("restart", config?.can_restart && config.state === "running");
    const powerAvailable = vmPresent() || state.status.effective.includes("native");
    show("configPower", config && powerAvailable);
    $("configPower").disabled = disconnectedAtRead || $("powerVM").disabled;
    text("configPower", $("powerVM").querySelector("span").textContent);
    if (!config) return;
    const c = config, running = c.state === "running";
    const memoryChanged = running && c.running_memory_mb !== c.memory_mb;
    const cpuChanged = running && c.cpus !== cpuCores();
    const waiting = memoryChanged || cpuChanged || (c.desktop_state === "ready" && running);
    const now = running ? "　·　" + c.cpus + " 核　" + gb(c.running_memory_mb) + " GB 内存" : "";
    text("configState", (states[c.state] || "状态未知") + now);
    text("configNote", waiting ? "有设置将在重启后生效。" : "设置自动保存，工作盘上限需单独保存。");
    limits.vm.update(c.memory_mb / 1024, 1, c.max_memory_mb / 1024, c.max_memory_mb >= 1024 ? "最多 " + gb(c.max_memory_mb) + " GB" : "资源不足");
    text("vmLimitHint", c.max_memory_mb < 1024 ? "请先把首页内存上限提高到至少 1.5 GB。" :
      memoryChanged ? "当前使用 " + gb(c.running_memory_mb) + " GB。重启后使用 " + gb(c.memory_mb) + " GB。" :
      "已为虚拟机程序预留 512 MB。使用桌面至少需要 3 GB 客机内存。");
    const min = Math.max(10, c.min_disk_gb);
    diskInput.update(c.disk_gb, min, c.max_disk_gb, !changing());
    text("diskHint", "已用 " + size(c.used_bytes) + (c.max_disk_gb >= min ? "，可设 " + min + " 至 " + c.max_disk_gb + " GB。" : "，可用空间不足。"));
    renderIdle(c.idle_minutes);
    text("cpuNow", running ? "当前 " + c.cpus + " 核" : "未运行");
    text("cpuPlan", "跟随首页限额，下次开机使用 " + cpuCores() + " 核。");
    renderGeometry(c.desktop_geometry);
    renderDPI(c.desktop_dpi);
    drawDesktop(c);
    if (tab === "tools" && !running) {
      text("toolTitle", "已安装的工具");
      text("toolHint", "请先在首页开机，再查看虚拟机里的工具。");
      $("toolList").replaceChildren();
    }
    show("readTools", running);
    text("imageVersion", c.image_version || "未提供");
    text("desktopVersion", c.desktop_version || "未提供");
    text("hyperVersion", c.qemu_version || "未提供");
    for (const id of ["clear", "reset"]) $(id).disabled = !c.can_clear || !c.disk_token;
    text("careNote", c.can_clear ? "只操作本次演示的临时盘。" : "请先关闭虚拟机，等文件传输和任务结束后再维护。");
  }

  function drawDesktop(c) {
    const layer = c.desktop_state;
    const running = c.state === "running";
    const installed = layer === "attached";
    const prepare = layer === "missing" || layer === "error";
    const canView = mac() && installed && running && c.running_memory_mb >= 3072;
    text("layerTitle", "桌面环境 · " + (layers[layer] || "状态未知"));
    let hint = "准备桌面后，在下一次开机时启用。";
    if (layer === "ready") hint = running ? "准备已完成。请重启虚拟机来启用桌面。" : "下次开机时启用桌面。";
    if (installed) hint = "画面大小和文字缩放在下次打开桌面时生效。";
    if (running && c.running_memory_mb < 3072) hint += " 当前分配不足 3 GB，请调整虚拟机内存并重启。";
    else if (!running && c.memory_mb < 3072) hint += " 开桌面需要至少 3 GB 客机内存。";
    text("layerDetail", hint);
    show("prepare", prepare || canView);
    text("prepare", canView ? "打开桌面" : "准备桌面");
    $("prepare").disabled = changing();
    text("viewerHelp", mac() ? "本机演示只检查打开桌面的回执，不会启动图形窗口。" :
      "此 Windows 样例可以准备桌面和保存显示设置，未提供原版的桌面启动器。");
  }

  async function updateConfig(path, data, message) {
    const c = await request(path, data);
    if (mainDialog.open) config = c;
    accept(await request("api/state"));
    drawConfig();
    if (tab === "tools" && mainDialog.open) await readTools();
    toast(message);
  }
  function patch(data) {
    return change(() => updateConfig("api/vm/config", data, "虚拟机设置已保存"));
  }

  on("restart", () => change(async () => {
    if (!config?.can_restart || !await ask("重启虚拟机？", "正在运行的任务和连接会中断。保存的内存、CPU 和桌面配置将在开机时生效。", "重启", true)) return false;
    await updateConfig("api/vm/restart", { confirm: true }, "已提交重启请求");
  }));
  on("prepare", () => change(async () => {
    if (config?.desktop_state === "attached" && mac()) {
      const result = await request("api/vm/viewer", {});
      if (!result?.url?.startsWith("about:blank#")) throw new Error("未收到演示窗口的回执。");
      toast("已收到演示桌面回执，不打开真实窗口。");
      return;
    }
    if (config?.desktop_state === "missing" &&
        !await ask("准备 Linux 桌面？", "本次只核对演示内置文件，桌面会在下次开机时启用。", "准备桌面")) return false;
    await updateConfig("api/vm/prepare-desktop", {}, "桌面已准备，将在下次开机时启用");
  }));

  async function readTools() {
    if (tab !== "tools" || !mainDialog.open || config?.state !== "running") return;
    const turn = ++toolsKey, v = view;
    const current = () => turn === toolsKey && v === view && tab === "tools" && config?.state === "running";
    text("toolHint", "正在读取工具清单…");
    try {
      const result = await request("api/vm/tools");
      if (!current()) return;
      const tools = (result.tools || []).slice().sort((a, b) => Number(Boolean(b.removable)) - Number(Boolean(a.removable)));
      text("toolTitle", "已安装的工具");
      text("toolHint", tools.length ? "其中 " + tools.filter(row => row.removable).length + " 个可移除。" : "暂时没有工具记录。");
      $("toolList").replaceChildren(...tools.map(tool => {
        const row = element("li", "split"), wrap = element("div");
        wrap.append(element("b", "", tool.name), element("small", "", [tool.kind, tool.status, tool.reason].filter(Boolean).join(" · ")));
        row.append(wrap);
        if (tool.removable) {
          const button = element("button", "danger", "移除");
          button.setAttribute("aria-label", "移除 " + tool.name);
          button.addEventListener("click", () => change(async () => {
            if (!await ask("移除 " + tool.name + "？", "只会修改临时工作盘里的工具记录。", "移除", true)) return false;
            await request("api/vm/tools/remove", { kind: tool.kind, name: tool.name });
            await readTools();
            toast("已移除 " + tool.name);
          }));
          row.append(button);
        }
        return row;
      }));
    } catch (err) {
      if (current()) { $("toolList").replaceChildren(); text("toolHint", err.message); }
    }
  }
  on("readTools", readTools);

  async function verify(local) {
    const result = await request("api/vm/verify", local ? { local_only: true } : {});
    text("verifyText", result.ok ? "内置样例文件核对通过。" :
      (result.detail || "样例文件核对未通过。") + (result.repair_ready ? " 修复文件已就绪。" : ""));
  }
  on("verify", () => change(() => verify(false)));
  on("import", () => change(async () => {
    if (!await ask("导入内置样例包？", "只使用随演示提供的 qa-guest.zip，导入后会核对样例文件。", "导入")) return false;
    const result = await request("api/vm/import-package", {});
    if (!result.ok) throw new Error(result.detail || "导入失败");
    await verify(true);
    accept(await request("api/state"));
  }));

  function diskAction(reset) {
    return change(async () => {
      // Capture the token of the displayed disk, never the one obtained
      // after confirmation. A rejected action must require a new prompt.
      const token = config?.disk_token;
      if (!token || !config.can_clear) return false;
      const title = reset ? "重置系统改动？" : "清空工作盘？";
      const body = reset ? "将保留临时工作盘的项目，并重新启动虚拟机。" :
        "将移除本次演示虚拟机中的项目和工具记录。清空后无法撤销。";
      if (!await ask(title, body, reset ? "重置并开机" : "确认清空", true)) return false;
      await updateConfig(reset ? "api/vm/reset-system" : "api/vm/clear",
        { confirm: true, disk_token: token }, reset ? "系统已重置" : "临时工作盘已清空");
      diskInput.reset();
    });
  }
  on("clear", () => diskAction(false));
  on("reset", () => diskAction(true));
  poll();
})();
