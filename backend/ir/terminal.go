package ir

// TerminalState 是一次流式响应在网关视角下的终止状态。
// 它与 StopReason（业务终止原因）正交：PrematureEOF/Failed/Canceled 时 StopReason 通常为空。
type TerminalState string

const (
	TerminalInProgress       TerminalState = "in_progress"
	TerminalCompleted        TerminalState = "completed"
	TerminalIncompleteBudget TerminalState = "incomplete_budget"
	TerminalIncompleteClient TerminalState = "incomplete_client"
	TerminalFailed           TerminalState = "failed"
	TerminalPrematureEOF     TerminalState = "premature_eof"
	TerminalCanceled         TerminalState = "canceled"
)

// TerminalInfo 是终止事实的只读快照。所有字段只陈述已发生的事实，不做乐观推测。
type TerminalInfo struct {
	State             TerminalState `json:"state"`
	SawTerminalSignal bool          `json:"saw_terminal_signal"`
	SawErrorEvent     bool          `json:"saw_error_event"`
	StopReason        StopReason    `json:"stop_reason,omitempty"`
	ErrorKind         ErrorKind     `json:"error_kind,omitempty"`
	ErrorCode         string        `json:"error_code,omitempty"`
	Usage             *Usage        `json:"usage,omitempty"`
	IncompleteTools   bool          `json:"incomplete_tools,omitempty"`
	FramesReceived    int64         `json:"frames_received"`
}

// PrematureEOF 报告该流是否未达业务终止信号即结束。
func (t TerminalInfo) PrematureEOF() bool { return t.State == TerminalPrematureEOF }

// NormalForClient 报告该终止状态是否允许编码成客户端的“正常完成”帧序列。
func (t TerminalInfo) NormalForClient() bool {
	switch t.State {
	case TerminalCompleted, TerminalIncompleteBudget, TerminalIncompleteClient:
		return true
	default:
		return false
	}
}

// Clone 返回深拷贝，避免 Usage 指针共享污染解码器内部累加值。
func (t TerminalInfo) Clone() TerminalInfo {
	out := t
	if t.Usage != nil {
		u := *t.Usage
		out.Usage = &u
	}
	return out
}

// TerminalStateForStopReason 把已确认的业务 StopReason 归类为终止状态。
// 空串表示上游确实未给原因（如仅见 message_stop），归入 Completed 而不伪造 StopReason。
func TerminalStateForStopReason(sr StopReason) TerminalState {
	switch sr {
	case StopMaxTokens, StopContextWindow, StopMaxMessages:
		return TerminalIncompleteBudget
	case StopContentFilter, StopSteered, StopPauseTurn, StopIncomplete:
		return TerminalIncompleteClient
	default:
		return TerminalCompleted
	}
}
