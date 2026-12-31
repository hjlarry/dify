package usecase

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type TransferStore interface {
	ReserveTransfer(context.Context, domain.Transfer, int32, int32) (domain.Transfer, []string, error)
	LiveTransfer(context.Context, string) (domain.Transfer, error)
	ClaimTransfer(context.Context, domain.Transfer) (bool, error)
	ReleaseTransfer(context.Context, domain.Transfer) error
	ExistingTransfers(context.Context, []string) ([]string, error)
	ExpiredTransfers(context.Context, int32) ([]string, error)
	DeleteTransfer(context.Context, string) error
}

type TransferLimits struct {
	TTL, PerOwner, Active int32
	Bytes                 int64
}

type Transfers struct {
	store   TransferStore
	objects blob.Store
	limits  TransferLimits
	slots   chan struct{}
}

type TransferTicket struct {
	domain.Transfer
	Token string
}

func NewTransfers(store TransferStore, objects blob.Store, l TransferLimits) *Transfers {
	return &Transfers{store: store, objects: objects, limits: l, slots: make(chan struct{}, l.Active)}
}

func (s *Transfers) MaxBytes() int64 { return s.limits.Bytes }

// One slot per request, including a request that references many IDs.
func (s *Transfers) Hold() (func(), error) {
	select {
	case s.slots <- struct{}{}:
		return func() { <-s.slots }, nil
	default:
		return nil, identity.Reject(429, "transfers_busy", "This server is moving as many files as it allows.")
	}
}

func transferHash(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func TransferTime(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.UTC().Format(time.RFC3339)
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func missingTransfer(id string) error {
	return identity.Reject(404, "upload_not_found", "No upload "+id+" for this login. It is unknown, expired, or was dropped to make room. Prepare and send again.")
}

func (s *Transfers) reserve(ctx context.Context, owner, direction string, folder bool) (TransferTicket, error) {
	if owner == "" {
		return TransferTicket{}, domain.ErrForbidden
	}
	var b [32]byte
	_, _ = rand.Read(b[:])
	token := base64.RawURLEncoding.EncodeToString(b[:])
	t := domain.Transfer{Owner: owner, ID: uuid.NewString(), TokenDigest: transferHash([]byte(token)), Direction: direction, Folder: folder}
	t, expired, err := s.store.ReserveTransfer(ctx, t, s.limits.TTL, s.limits.PerOwner)
	if err != nil {
		return TransferTicket{}, err
	}
	// These rows are already expired. A failed removal stays queued for the
	// worker and does not invalidate the new ticket.
	_ = s.removeExpired(ctx, expired)
	return TransferTicket{Transfer: t, Token: token}, nil
}

func (s *Transfers) Prepare(ctx context.Context, owner string, folder bool) (TransferTicket, error) {
	return s.reserve(ctx, owner, "in", folder)
}

func (s *Transfers) Open(ctx context.Context, id, token, direction string) (domain.Transfer, error) {
	t, err := s.store.LiveTransfer(ctx, id)
	if errors.Is(err, domain.ErrTransferGone) {
		return domain.Transfer{}, missingTransfer(id)
	}
	if err != nil {
		return domain.Transfer{}, err
	}
	if subtle.ConstantTimeCompare([]byte(t.TokenDigest), []byte(transferHash([]byte(token)))) != 1 || t.Direction != direction {
		return domain.Transfer{}, missingTransfer(id)
	}
	if !time.Now().Before(t.LinkExpiry()) {
		if direction == "in" {
			return domain.Transfer{}, identity.Reject(410, "upload_link_expired", "The upload link has expired. Prepare again.")
		}
		return domain.Transfer{}, identity.Reject(410, "download_link_expired", "The download link has expired. Pass the id to an operation, or run the operation again for a new link.")
	}
	return t, nil
}

func (s *Transfers) TooLarge() error {
	return identity.Reject(413, "upload_too_large", fmt.Sprintf("The file is larger than this server's limit of %.6g MiB.", float64(s.limits.Bytes)/(1<<20)))
}

func (s *Transfers) validate(f domain.TransferFile) error {
	if int64(len(f.Data)) > s.limits.Bytes {
		return s.TooLarge()
	}
	for _, v := range []struct{ name, value string }{{"file name", f.Name}, {"MIME type", f.Media}} {
		if !utf8.ValidString(v.value) || strings.ContainsRune(v.value, 0) {
			return identity.Reject(400, "bad_request", "Invalid "+v.name+".")
		}
		if utf8.RuneCountInString(v.value) > 255 {
			return identity.Reject(400, "upload_field_too_long", "The "+v.name+" is longer than 255 characters. Send the file under a shorter one.")
		}
	}
	return nil
}

func (s *Transfers) Receive(ctx context.Context, id, token string, f domain.TransferFile) (domain.Transfer, error) {
	// Recheck after the body has arrived. A slow request may outlive its link.
	t, err := s.Open(ctx, id, token, "in")
	if err != nil {
		return domain.Transfer{}, err
	}
	if err = s.validate(f); err != nil {
		return domain.Transfer{}, err
	}
	if t.Folder {
		if _, err = zip.NewReader(bytes.NewReader(f.Data), int64(len(f.Data))); err != nil {
			return domain.Transfer{}, identity.Reject(400, "upload_not_a_zip", "Send a zip of the folder's contents.")
		}
	}
	return s.put(ctx, t, f)
}

func (s *Transfers) Park(ctx context.Context, owner string, f domain.TransferFile) (TransferTicket, error) {
	if err := s.validate(f); err != nil {
		return TransferTicket{}, err
	}
	ticket, err := s.reserve(ctx, owner, "out", false)
	if err != nil {
		return TransferTicket{}, err
	}
	ticket.Transfer, err = s.put(ctx, ticket.Transfer, f)
	if err != nil {
		return TransferTicket{}, err
	}
	return ticket, nil
}

func (s *Transfers) put(ctx context.Context, t domain.Transfer, f domain.TransferFile) (domain.Transfer, error) {
	t.Digest, t.Name, t.Media, t.Size = transferHash(f.Data), f.Name, f.Media, int64(len(f.Data))
	claimed, err := s.store.ClaimTransfer(ctx, t)
	if err != nil {
		return domain.Transfer{}, err
	}
	key := "file_transfers/" + t.ID
	if claimed {
		if err = s.objects.Create(ctx, key, f.Data); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			return domain.Transfer{}, errors.Join(err, s.store.ReleaseTransfer(cleanup, t))
		}
	}
	// A concurrent eviction can delete the row before a writer publishes the
	// object. Check the live row after publication, even on client disconnect.
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	current, err := s.store.LiveTransfer(check, t.ID)
	if errors.Is(err, domain.ErrTransferGone) {
		if claimed {
			if err = s.objects.Remove(check, key); err != nil {
				return domain.Transfer{}, err
			}
		}
		return domain.Transfer{}, missingTransfer(t.ID)
	}
	if err != nil {
		return domain.Transfer{}, err
	}
	if current.Received.IsZero() {
		return domain.Transfer{}, missingTransfer(t.ID)
	}
	if current.Digest != t.Digest {
		return domain.Transfer{}, identity.Reject(409, "upload_already_received", "This upload already holds a different file. Prepare again to send another.")
	}
	return current, nil
}

func (s *Transfers) read(ctx context.Context, t domain.Transfer) ([]byte, error) {
	data, err := s.objects.Read(ctx, "file_transfers/"+t.ID, s.limits.Bytes)
	if errors.Is(err, fs.ErrNotExist) || err == nil && (int64(len(data)) != t.Size || transferHash(data) != t.Digest) {
		return nil, missingTransfer(t.ID)
	}
	return data, err
}

func (s *Transfers) Download(ctx context.Context, id, token string) (domain.Transfer, []byte, error) {
	t, err := s.Open(ctx, id, token, "out")
	if err != nil {
		return domain.Transfer{}, nil, err
	}
	data, err := s.read(ctx, t)
	return t, data, err
}

func (s *Transfers) removeExpired(ctx context.Context, ids []string) error {
	var problems []error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.objects.Remove(ctx, "file_transfers/"+id); err != nil {
			problems = append(problems, err)
		} else if err = s.store.DeleteTransfer(ctx, id); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func (s *Transfers) Purge(ctx context.Context, batch int32) error {
	for batch > 0 {
		ids, err := s.store.ExpiredTransfers(ctx, batch)
		if err != nil {
			return err
		}
		if err = s.removeExpired(ctx, ids); err != nil {
			return err
		}
		if len(ids) < int(batch) {
			break
		}
	}
	return nil
}

// Sweep catches a crash between publishing an object and checking a
// concurrent eviction. Live and expired records are both left to Purge.
func (s *Transfers) Sweep(ctx context.Context) error {
	return s.objects.Visit(ctx, "file_transfers", func(names []string) error {
		ids := slices.DeleteFunc(names, func(name string) bool {
			id, err := uuid.Parse(name)
			return err != nil || id.String() != name
		})
		if len(ids) == 0 {
			return nil
		}
		stored, err := s.store.ExistingTransfers(ctx, ids)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !slices.Contains(stored, id) {
				if err := s.objects.Remove(ctx, "file_transfers/"+id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
