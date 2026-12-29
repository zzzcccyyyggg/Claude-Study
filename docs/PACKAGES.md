# 离线软件包检查

[工作区管理](WORKSPACE.md) · [整机依赖](../workspace/packages.go) · [通信区清单](../workspace/packages_comm.go) · [测试](../workspace/packages_test.go)

这两项检查只读取调用者提供的合成记录。它们不探测运行环境，不读取软件目录，不请求清单里的网址，也不执行安装、升级或服务操作。返回的计划描述还缺什么，以及现有材料能否通过校验。

## 整机依赖

`workspace.HostPackageNames(version)` 按固定顺序返回 48 个去重后的依赖名。`workspace.CheckHostPackages(req)` 接收以下格式的记录。在离线管理入口中，`host-packages` 的 `payload` 可直接使用这个对象。

```json
{
  "version": "24.04",
  "installed": "xfce4\t4.18.1\tii \nxrdp\t0.9.17\tii \n",
  "chromeFiles": ["google-chrome-stable_demo_amd64.deb"]
}
```

每一行按制表符分为包名、版本和状态。仅处理恰好三列且状态去除首尾空白后以 `ii` 开头的记录。同一包的最后一条已安装记录生效。示例中缺 46 项，`xrdp` 的版本不符，但它已安装，`prepareXRDP` 为假。

|合成版本|xfce4 前缀|xrdp 前缀|tigervnc-standalone-server 前缀|运行库名称|
|---|---|---|---|---|
|22.04|4.16|0.9.17|1.12.|基准名称|
|24.04|4.18|0.9.24|1.13.|8 项改用 t64 后缀|
|26.04|4.20|0.10.|1.15.|8 项改用 t64 后缀|

版本为空或不在表中时使用基准清单。是否允许创建工作区，由独立的[环境检查](WORKSPACE.md#环境检查)判断。

- `packagesMissing` 仅包含缺失依赖，`versionProblems` 仅包含已安装但前缀不符的项目。版本提示不触发升级，也不阻止就绪。
- `chromeDeb` 只检查合成缓存清单里是否有以 `google-chrome-stable_` 开头、以 `_amd64.deb` 结尾的名字。`needChrome` 与它相反。名称匹配不能证明文件完整。
- `ready` 需要全部依赖齐备并存在浏览器缓存记录。`prepareXRDP` 只在 `xrdp` 缺失时为真，表示首次准备前需要考虑的服务约束。

## 通信区清单

`workspace.ParseCommSpec(raw)` 校验 JSON 清单。`workspace.CheckCommPackages(req)` 同时计算当前状态与补齐计划。以下对象可作为离线管理请求 `comm-packages` 的 `payload`。其中备用材料是三个合成字节，示例只用于说明摘要校验。

```json
{
  "spec": {
    "wechat": {
      "file": "demo.deb",
      "version": "1.2.3",
      "url": "https://example.invalid/demo.deb",
      "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    },
    "wheels": [{
      "file": "ocr.whl",
      "url": "https://example.invalid/ocr.whl",
      "sha256": "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
    }]
  },
  "cached": ["demo.deb"],
  "bridgeInstalled": true,
  "uploads": {"ocr.whl": "eHl6"},
  "fallback": {"ocr.whl": "YWJj"}
}
```

此时 `ready` 为假，`missing` 包含 `ocr.whl`。上传的合成内容不匹配，`steps` 中对应项的 `uploadRejected` 为真。备用内容通过 SHA-256 校验，`remaining` 为空，`canPrepare` 为真。调用结束后输入记录不变。

### 清单约束

- 主包使用小写 `.deb` 扩展名，版本由 2 到 4 段十进制数字组成。至少有一个小写 `.whl` 文件。名称按大小写精确去重，长度为 1 至 201 个 ASCII 字符，以字母或数字开头，后续允许字母、数字和 `._+-`。
- 每项都需要 64 位小写十六进制 SHA-256，以及以 `https://` 开头、没有空白且不超过 1,000 个字符的网址标签。只校验字段格式，不判断站点是否存在或可信。
- 缺少清单、结构不合法分别返回 `missing-spec`、`invalid-spec`。这两种情况下 `wechatVersion` 为 `null`，不报告桥组件状态。

### 检查顺序

先按主包和清单中的依赖顺序核对 `cached`。该列表只代表合成的普通文件记录，已存在的条目不重新计算摘要。对缺失项先检查 `uploads`，再检查 `fallback`。二者都是按文件名提供的字节映射，JSON 使用 Base64。首次缺少材料或备用内容摘要不符时停止，分别返回 `missing` 或 `hash-mismatch`。全部文件满足后仍需 `bridgeInstalled` 为真，否则返回 `bridge-unavailable`。

`ready` 始终反映原始清单和桥组件状态，`canPrepare` 表示按现有材料模拟补齐后的结论。没有验证软件本身、签名、文件权限和真实安装结果。

在仓库根目录运行 `go test -count=1 -run '^Test(HostPackage|CommPackage|CommManifest)' ./workspace`。测试覆盖版本回退、状态行解析、边界值、缓存命中、摘要不符、备用材料和首个失败后的停止行为。
