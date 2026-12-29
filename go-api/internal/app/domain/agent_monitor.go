package domain

type LogIdentity struct {
	ID, Name                   string
	IconType, Icon, Background *string
}

// A delegated source displays the caller but remains on the target app.
func (s LogIdentity) Source(id, kind, app string) View {
	return View{"id": id, "type": kind, "app_id": app, "app_name": s.Name, "app_icon_type": s.IconType, "app_icon": s.Icon, "app_icon_background": s.Background, "workflow_id": nil, "workflow_version": nil, "node_id": nil}
}
