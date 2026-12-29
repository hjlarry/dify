package domain

import (
	"errors"
	"time"
)

var ErrTransferGone = errors.New("file transfer is unavailable")

// A transfer belongs to a login, independently of the workspace where the
// file is eventually used. Only the token digest is persisted.
type Transfer struct {
	ID, Owner, TokenDigest, Direction string
	Folder                            bool
	Created, Expires, Received        time.Time
	Name, Media, Digest               string
	Size                              int64
}

func (t Transfer) LinkExpiry() time.Time {
	deadline := t.Created.Add(5 * time.Minute)
	if deadline.Before(t.Expires) {
		return deadline
	}
	return t.Expires
}

type TransferFile struct {
	Path, Name, Media string
	Data              []byte
}
