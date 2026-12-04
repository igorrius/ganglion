// Package files keeps what people send to the node: a row for each file of a
// message, and, once the agent opens a file, its bytes under their SHA-256 in
// a folder with a time to live and a cap on the total (R-FILE-1, R-FILE-2,
// ADR-0119). The package knows a file by the node's own id; how a channel
// hands over the bytes is a FetchFunc the composition root supplies.
package files

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/igorrius/ganglion/sqlitedb"
)

//go:embed migrations/*.sql
var migrations embed.FS

// rowsRetain is how long a row is kept. Housekeeping runs inside Record, so
// the table does not grow for ever on a node that receives files; the bytes
// go sooner, by files.keep (a place of the janitor) and files.max_total.
const rowsRetain = 90 * 24 * time.Hour

// idAlphabet is Crockford's base32 in lower case: no letter that looks like
// a digit, so a model and a person copy an id without a slip.
const idAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

// idLen is the characters after the "f" of an id. The id is only a handle:
// what keeps a file inside its conversation is the check in Get, not the
// secrecy of the id.
const idLen = 7

// maxIDTries bounds the attempts to find a free id.
const maxIDTries = 8

// ErrNotFound means there is no such file in the conversation. A file of
// another conversation gives the same error, so an id does not tell whether
// it exists elsewhere.
var ErrNotFound = errors.New("files: no such file")

// Item is a file as a message brings it. Name and MIME are the sender's
// words: outside text, never a path.
type Item struct {
	Conv       string // the conversation the file came in
	MsgRef     string // the channel's reference of the message
	Sender     string // the principal who sent it
	Channel    string // the transport that holds the bytes
	ChannelRef string // the channel's own reference of the file
	Kind       string // document, photo, ...
	Name       string
	MIME       string
	Size       int64 // bytes the channel reported; 0 when it did not say
}

// File is a recorded Item with the node's own data.
type File struct {
	Item
	ID      string
	Digest  string    // SHA-256 in hex; empty until the bytes were fetched
	Fetched time.Time // zero until fetched
	Created time.Time
}

// migrate applies the "files" component's migrations.
func migrate(ctx context.Context, db *sql.DB) error {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	return sqlitedb.Migrate(ctx, db, "files", sub)
}

// Record writes the row of a file when its message becomes a turn and
// returns the file's id. The same file of the same message in the same
// conversation gets the same id, so a turn that runs again after a restart
// adds nothing (R-DLV-3). Rows older than 90 days are removed in the same
// call.
func (s *Store) Record(ctx context.Context, it Item) (string, error) {
	var id string
	err := sqlitedb.Immediate(ctx, s.db, func(c *sql.Conn) error {
		now := s.now()
		if _, err := c.ExecContext(ctx, `DELETE FROM files WHERE created_ms < ?`, now.Add(-rowsRetain).UnixMilli()); err != nil {
			return err
		}
		err := c.QueryRowContext(ctx, `SELECT id FROM files WHERE channel = ? AND channel_ref = ? AND conv = ? AND msg_ref = ?`,
			it.Channel, it.ChannelRef, it.Conv, it.MsgRef).Scan(&id)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		id, err = insert(ctx, c, it, now)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("files: record: %w", err)
	}
	return id, nil
}

// insert writes a new row under a free id.
func insert(ctx context.Context, c *sql.Conn, it Item, now time.Time) (string, error) {
	for range maxIDTries {
		id, err := newID()
		if err != nil {
			return "", err
		}
		res, err := c.ExecContext(ctx, `INSERT INTO files (id, conv, msg_ref, sender, channel, channel_ref, kind, name, mime, size, created_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			id, it.Conv, it.MsgRef, it.Sender, it.Channel, it.ChannelRef, it.Kind, it.Name, it.MIME, it.Size, now.UnixMilli())
		if err != nil {
			return "", err
		}
		if n, err := res.RowsAffected(); err != nil || n == 1 {
			return id, err
		}
	}
	return "", errors.New("no free id")
}

// newID returns "f" and idLen random characters.
func newID() (string, error) {
	var b [idLen]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := make([]byte, 0, idLen+1)
	id = append(id, 'f')
	for _, v := range b {
		id = append(id, idAlphabet[v&31])
	}
	return string(id), nil
}

// Get returns the file id of conversation conv. It is ErrNotFound when
// there is no such id or it belongs to another conversation: the same error
// for both, so a caller learns nothing about another chat's files.
func (s *Store) Get(ctx context.Context, conv, id string) (File, error) {
	var (
		f                 File
		fetchedMS, creaMS int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT id, conv, msg_ref, sender, channel, channel_ref, kind, name, mime, size, digest, fetched_ms, created_ms
		FROM files WHERE id = ? AND conv = ?`, id, conv).Scan(&f.ID, &f.Conv, &f.MsgRef, &f.Sender, &f.Channel, &f.ChannelRef,
		&f.Kind, &f.Name, &f.MIME, &f.Size, &f.Digest, &fetchedMS, &creaMS)
	if errors.Is(err, sql.ErrNoRows) {
		return File{}, ErrNotFound
	}
	if err != nil {
		return File{}, fmt.Errorf("files: get: %w", err)
	}
	if fetchedMS > 0 {
		f.Fetched = time.UnixMilli(fetchedMS).UTC()
	}
	f.Created = time.UnixMilli(creaMS).UTC()
	return f, nil
}
