package archive

// Stored is the catalog identity and the immutable run membership of one
// V2 bundle. Source cleanup and restore also verify its seven tables.
type Stored struct {
	Bundle
	Tenant string
	IDs    []string
	Window Window
}

// Inventory includes run IDs retained in an old shard index after an
// owner deleted the corresponding files. Never recreate those bundles.
type Inventory struct {
	Seen    map[string]bool
	Entries []Stored
}
