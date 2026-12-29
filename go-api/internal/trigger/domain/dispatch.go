package domain

import "errors"

const (
	ScheduleTrigger = "trigger-schedule"
	WebhookTrigger  = "trigger-webhook"
	PluginTrigger   = "trigger-plugin"
)

var ErrUnavailable = errors.New("trigger is not available")

// Delivery holds one attempt to admit an event. The log and publication
// survive a restart. Reclaiming it changes Task, fencing the earlier writer.
type Delivery struct {
	Log, Task, Reservation            string
	Tenant, App, Workflow, Node, Kind string
	Actor, Role, Session              string
	Inputs, Metadata                  map[string]any
	Plugin, Endpoint                  string
}
