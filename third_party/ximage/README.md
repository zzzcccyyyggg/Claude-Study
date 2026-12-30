# 图片解码依赖

本目录保留 [golang.org/x/image v0.49.0](https://go.googlesource.com/image/+/refs/tags/v0.49.0/) 的 WebP 和 BMP 解码源码及所需的 RIFF、VP8、VP8L 和 safemath 包。源码、[LICENSE](LICENSE) 和 [PATENTS](PATENTS) 均与上游发布包字节一致。这里的 `go.mod` 只保留模块名与 Go 版本。所选代码仅依赖 Go 标准库和本目录中的包。

- 上游提交 `eae7e8f60254a10df19f06d97f8ea61e95408f32`
- 完整模块的 Go 校验和 `h1:Qtqdy1fMtVp/Lg1555q6Xv/m6KmImY62ehi5b+qsbxI=`
- [文件清单](SHA256SUMS)记录 17 个源码文件以及两份上游声明的 SHA-256。

仓库根目录使用 `replace` 指向这里。构建和测试不需要网络、外部动态库或预热的模块缓存。核对上游版本时可在独立目录运行 `go mod download -json golang.org/x/image@v0.49.0`，确认 `Sum` 后，将 `Dir` 中对应的 19 份原文件与清单比较。
