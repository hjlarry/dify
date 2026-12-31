package archive

// Stored is the catalog identity and the immutable run membership of one
// V2 bundle. Source cleanup and restore also verify its seven tables.
type Stored struct {
	Bundle
	IDs    []string
	Window Window
}
