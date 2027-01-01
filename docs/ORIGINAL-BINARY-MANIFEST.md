# 原始二进制证据清单

这些二进制来自本地留存快照，仓库不直接分发 ELF 或原始安装包。清单用于把 IDA 记录、字符串和当前源码构建结果绑定到明确输入。

| 样本 | 字节数 | SHA-256 |
| --- | ---: | --- |
| 原始部署 `/usr/local/sbin/compute-gate` | 3559550 | `4b13b281e5deaa67bfaed3158686669e42802ec84b09ff9377ef917ccc53d317` |
| 原始部署 `/usr/local/bin/pc-agent` | 3170430 | `a722a3a9aec46d59b43602ac3663f9e7e3d12c6d00e69e488eacfeb407b19272` |
| 电脑端样本 `vm-agent-installed.elf` | 8130686 | `187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0` |
| 原始部署 `/usr/local/bin/pc` | 165139 | `3d293c4f3c3117c23e1e98bfb4618f84d483e108ade7a7440a3ebc1c14099e65` |

当前仓库只提交源码、明文部署树和验证脚本。`pc-agent`、`compute-gate` 和 `vm-agent` 的现有实现均以这些样本、调用图和协议回归为依据。真实二进制仍需在受控主机自行提供。
