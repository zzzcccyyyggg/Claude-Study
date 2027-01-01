package main

// A cancel is a single observation. Even a completed job grants no file access.
func (j labTask) cancelOutput(out row) bool {
	if j.Cancel == nil || j.Cancel.TransferLimited || !matchesProgress(j.Cancel.Progress, 1) || len(j.Trace) != 1 || j.Trace[0] != "cancel" || j.File != nil || j.Text != "" || j.Receipt != nil ||
		j.WaitInfo != nil || j.Deferred != nil || j.ReadyImage != nil || j.Upload != nil || j.ResultTooLarge ||
		j.ReceiverProcess || j.Reused != 0 || j.Saved != 0 || j.SavedBytes != 0 {
		return false
	}
	text, ok := j.Cancel.stdout(j)
	if !ok {
		return false
	}
	if out != nil {
		out["stdout"], out["exit_code"] = text, 0
		r := j.Cancel
		switch {
		case r.Checksum != nil:
			out["sha256"], out["size"] = r.Checksum.SHA256, r.Checksum.Bytes
		case r.Unpacked != nil:
			out["path"], out["files"], out["size"] = r.Unpacked.Path, r.Unpacked.Files, r.Unpacked.Bytes
		case r.Frame != nil:
			out["path"] = r.Frame.Path
		case r.Output != nil:
			out["path"], out["size"] = r.Output.Path, r.Output.Bytes
		}
	}
	return true
}
