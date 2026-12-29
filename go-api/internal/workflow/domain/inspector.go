package domain

import "time"

// OutputSnapshot is a single read of the run graph, resolvable Agent jobs,
// and the latest execution of each top-level node. Outputs retain JSON order.
type OutputSnapshot struct {
	Run, Status, Graph string
	Cursor             int64
	Jobs               map[string]string
	Records            map[string]OutputRecord
}

type OutputRecord struct {
	Kind, Title, Status, Outputs, Metadata string
	Started, Finished                      time.Time
}

type OutputChanges struct {
	Status string
	Cursor int64
	Nodes  []string
	More   bool
}
