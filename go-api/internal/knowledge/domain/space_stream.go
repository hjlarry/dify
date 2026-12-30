package domain

import "io"

// A client presents an existing scoped capability. This path never mints
// credentials, accepts a destination, or forwards the Console session.
type ProductStream struct {
	Token              string `json:"-"`
	Trace, Space, Task string
	Query              map[string]string
	Payload            Object
}

type SpaceEvents struct {
	Status  int
	Headers map[string]string
	Body    io.ReadCloser
}
