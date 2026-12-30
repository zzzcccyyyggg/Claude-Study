package wxbridge

// DispatchFailure returns an unprefixed reply for the original speaker
// and, for a group only, a separate diagnostic for its primary contact.
// Do not echo a backend error string or a sensitive request into either.
func DispatchFailure(reason, question string, collecting, group bool) (speaker, admin string) {
	var why string
	switch reason {
	case "no-terminal":
		why = "找不到智能体的终端（没在运行，或者终端标题变了）"
	case "rejected":
		why = "智能体的终端没有接收这条输入"
	case "not-agent":
		why = "那个终端的画面不像智能体的界面，没有发"
	case "no-worktree":
		why = "还没有指定在目标工作区的哪个工作树里开（在通讯区的终端里用 wxbridge worktree 指定）"
	case "launch-failed":
		why = "没能在目标工作区里启动智能体"
	case "internal":
		why = "微信桥内部出错（通讯区的 ~/.wxbridge/log 里有记录）"
	default:
		why = "原因不明"
	}
	detail := "没发出去：" + why
	if collecting {
		detail = "取不到答复：" + why
		if !group {
			return detail, ""
		}
	}
	if preview := InflightGist(question); preview != "" {
		detail += "。「" + preview + "」"
	}
	if !group {
		return detail, ""
	}
	if collecting {
		return "这条的答复没取到（已经告诉管理员）", detail
	}
	return "这条没交给智能体（出了问题，已经告诉管理员）", detail
}
