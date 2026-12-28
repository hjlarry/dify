package domain

// Datasource and tool installations share the plugin credential schema.
type Datasource ToolProvider

func (p Datasource) Schema(kind string) []any            { return ToolProvider(p).Schema(kind) }
func (p Datasource) Fields(kind string) ([]Field, error) { return ToolProvider(p).Fields(kind) }
