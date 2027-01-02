# 微信答复与助手的提问回显

通信区收到的合成终端画面里，提问有时会换一种字形显示。以私聊发给 Codex 的“比较①和②”为例，助手画面依次出现三行。

```text
• 上一问回放 data/transfer/out/上一问.txt
› 比较1和2
• ① 和 ② 是两个项目。
```

在已核验的旧版离线站端上，这三行都进入了微信正文，还多出一条“上一问.txt”缺件提示。现在回给原私聊的是 `[codex] ① 和 ② 是两个项目。`。流程只用比较结果确定答复从哪里开始，圈号、重音、空格等字形仍取自答复本身。当前答复实际提及的缺件仍会提示。

## 归档依据

下表的文件均在 `recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/`。

| 位置 | 验证内容 |
| --- | --- |
| `common.py:82–87` | `squash` 先移除五种零宽字符，再做 NFKC 兼容规范化、去空白和小写转换。 |
| `screen_diff.py:119–178` | 从提问第一条非空行的比较结果取前 40 个字符，优先匹配带提示符的回显。续行逐条比较。回显已滚出时按出现次数抵消旧画面的行。 |
| `reply.py:64–94` | 私聊加助手前缀，群聊用原发话人的名字。 |
| `backend.py:31,266–271` | 空闲画面没有答复且本次等候不足 30 秒时，再等 3 秒。 |
| `dispatch.py:384,404–430` 和 `outfiles.py:303–329` | 答复交给文件提及处理，同一段旧文字也可能触发缺件提示。 |

对照脚本按归档清单核验长度和 SHA-256，只从前三个文件提取指定纯函数与常量。等待、文件提示、群私聊归属和确认以源码定位及离线站端的实际结果核验。整个过程使用本地临时会话和合成回执，无需连接微信或终端。

## 适用范围与兼容

- 仅三区 `backend` 事件中的 `after` 画面启用新比较。站端将 `wxbridge.ComparisonText` 传给单帧处理，复用已有 Unicode 15.0.0 数据。比较结果不决定收件人、句柄、群成员、文件路径或授权。正文继续经过既有敏感内容检查。
- `assistant` 和 `bridge-tick` 的内置模拟助手会自行构造短回显，继续沿用配套的生成和识别方式。例如它用 `i份` 表示 `İ份`。空屏继续等待，重复确认会被拒绝，错误的私聊证据无法确认群答复。
- 历史仍用 Revision 44。只有提取出的正文不同才记录可选的 `UnicodeEcho`，包括纠正成空答复、需要继续等待的情况。该标记参与当步结果摘要，重放时还须核实实际使用情况。标记不保存额外正文，也不出现在终端回执里。
- 旧历史保留已经生成的答复及关联提示。升级后续写才使用新规则。普通文字和识别结果相同的历史不增加字段。带新标记的记录应由支持这一标记的版本打开，未保证旧版读取新版记录。

## 独立复测

在源码根目录运行，Go 工具链需已在本机可用。

```powershell
go test -buildvcs=false -count=1 ./orca ./wxbridge ./cmd/station -run '^Test(ObservedEchoKey|Unicode|CompatibilityFormsOnlyForComparison|ReplyVersionedScreenCompletion|Screen|BridgeCollect|AssistantRoundTrip|DispatchStopRetains|MissingChannelHistory44)'
python -I -B -X utf8 scripts/wechat_echo_compare.py
```

独立脚本逐条核对 **14 组最终答复及一次空屏观察**。其中 11 组修正回显，3 组保持原结果。`exercise(binary, work)` 复用已编译站端，返回 **191 次交互、29 个会话**。涵盖 Codex 与 Claude、私聊与群聊、首行与续行、40 字边界、原始字形、真实提及与上一问残留、无回显、等待后重开和错误会话拒绝。

可选的 Windows 旧版复测给脚本追加 `--v77-station <旧版离线站端路径>`。脚本仅接受摘要为 `37f393ed13117ea53365b7468ec3e40fa7e7ca89f0101a2f939ac4550ede1698` 的已核验测试构建。旧版生成 9 条未领取历史，新版确认原答复和原缺件提示，再接收下一问并重开，核对原记录前缀与确认后不重发。该项另计 **30 次交互、4 个会话**。
