package domain

// CallStatusPage contains lifecycle facts only. Preview does not grant log
// access, even to the caller who launched this run.
type CallStatusPage struct {
	Run   string              `json:"workflow_run_id"`
	Items []PreviewCallStatus `json:"items"`
	Next  *string             `json:"next_call_id"`
}

type PreviewCallStatus struct {
	Call      string  `json:"call_id"`
	Node      string  `json:"node_id"`
	Execution string  `json:"node_execution_id"`
	Graph     *string `json:"graph_node_execution_id"`
	Status    string  `json:"status"`
	Requested *string `json:"stop_requested_at"`
	Confirmed *string `json:"stop_confirmed_at"`
	Terminal  *string `json:"terminal_at"`
}

type WorkflowCallNode struct {
	Execution string `json:"node_execution_id"`
	Node      string `json:"node_id"`
	Title     string `json:"title"`
}
