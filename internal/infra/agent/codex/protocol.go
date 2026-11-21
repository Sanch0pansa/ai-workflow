package codex

const (
	methodInitialize    = "initialize"
	methodInitialized   = "initialized"
	methodThreadStart   = "thread/start"
	methodThreadResume  = "thread/resume"
	methodTurnStart     = "turn/start"
	methodTurnInterrupt = "turn/interrupt"
	methodTurnCompleted = "turn/completed"
	methodToolCall      = "item/tool/call"
	methodItemStarted   = "item/started"
	methodItemCompleted = "item/completed"
	methodError         = "error"

	itemCommandExecution = "commandExecution"
	itemAgentMessage     = "agentMessage"
	itemFileChange       = "fileChange"

	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcServerError    = -32000
)
