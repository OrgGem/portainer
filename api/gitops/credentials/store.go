package credentials

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	portainer "github.com/portainer/portainer/api"
)

const (
	bucket    = "git_credentials"
	maxEvents = 100
)

type Store struct {
	conn portainer.Connection
}

// Only this private persistence type serializes ciphertext. Marshaling a
// Credential directly can never include either token or ciphertext.
type record struct {
	Credential
	Sealed []byte `json:"sealedToken"`
}

func (r *record) credential() *Credential {
	r.Credential.sealed = r.Sealed
	return &r.Credential
}

func New(conn portainer.Connection) *Store {
	return &Store{conn: conn}
}

func (s *Store) Init() error {
	return s.conn.SetServiceName(bucket)
}

func (s *Store) Read(tx portainer.Transaction, id int) (*Credential, error) {
	var r record
	if err := tx.GetObject(bucket, s.conn.ConvertToKey(id), &r); err != nil {
		return nil, err
	}
	if r.ID != id {
		return nil, errors.New("invalid Git credential record")
	}
	return r.credential(), nil
}

func (s *Store) List(tx portainer.Transaction) ([]Credential, error) {
	list := make([]Credential, 0)
	err := tx.GetAll(bucket, new(record), func(o any) (any, error) {
		list = append(list, *o.(*record).credential())
		return new(record), nil
	})
	return list, err
}

// Before inserting a new credential, check an existing record so a lost or
// replaced key cannot silently split the store across different keys.
func first(tx portainer.Transaction) (*Credential, error) {
	var existing *Credential
	found := errors.New("found Git credential")
	err := tx.GetAll(bucket, new(record), func(o any) (any, error) {
		existing = o.(*record).credential()
		return nil, found
	})
	if errors.Is(err, found) {
		return existing, nil
	}
	return nil, err
}

// Save must run in the caller's write transaction, alongside any source
// changes and checks for permissions, active references and version conflicts.
func (s *Store) Save(tx portainer.Transaction, c *Credential, token string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if (c.ID == 0 || token != "") && (strings.TrimSpace(token) == "" || strings.ContainsFunc(token, unicode.IsControl)) {
		return errors.New("a valid Git access token is required")
	}
	var previous *Credential
	var err error
	if c.ID == 0 {
		previous, err = first(tx)
	} else {
		previous, err = s.Read(tx, c.ID)
	}
	if err != nil {
		return err
	}
	aead, err := s.cipher(previous == nil)
	if err != nil {
		return err
	}
	if previous != nil {
		plain, err := previous.open(aead)
		clear(plain)
		if err != nil {
			return err
		}
	}

	next := *c
	if next.ID == 0 {
		next.ID = tx.GetNextIdentifier(bucket)
		if next.ID <= 0 {
			return errors.New("cannot allocate Git credential ID")
		}
		next.Version = 1
	} else {
		next.Version = previous.Version + 1
	}
	if token != "" {
		next.sealed = aead.Seal(nil, nil, []byte(token), next.associatedData())
	} else {
		if next.ServerURL != previous.ServerURL {
			return errors.New("changing the Git server requires a new token")
		}
		next.sealed = previous.sealed
	}
	if err := s.write(tx, &next); err != nil {
		return err
	}
	*c = next
	return nil
}

func (s *Store) write(tx portainer.Transaction, c *Credential) error {
	if len(c.History) > maxEvents {
		c.History = c.History[len(c.History)-maxEvents:]
	}
	return tx.UpdateObject(bucket, s.conn.ConvertToKey(c.ID), &record{Credential: *c, Sealed: c.sealed})
}

// RecordEvent appends audit information without invalidating credential references.
// Read the latest record inside the write transaction to preserve concurrent edits.
func (s *Store) RecordEvent(tx portainer.Transaction, id int, event Event) error {
	c, err := s.Read(tx, id)
	if err != nil {
		return err
	}
	c.History = append(c.History, event)
	return s.write(tx, c)
}

func (s *Store) Delete(tx portainer.Transaction, id int) error {
	return tx.DeleteObject(bucket, s.conn.ConvertToKey(id))
}

// RemoveUserAccess prunes a deleted user from every stored Git credential's
// access list without bumping Version or invalidating linked deployments.
func (s *Store) RemoveUserAccess(tx portainer.Transaction, userID portainer.UserID) error {
	if userID <= 0 {
		return nil
	}
	if err := tx.SetServiceName(bucket); err != nil {
		return err
	}
	list, err := s.List(tx)
	if err != nil {
		return err
	}
	for i := range list {
		c := &list[i]
		if !slices.Contains(c.UserAccesses, userID) {
			continue
		}
		filtered := make([]portainer.UserID, 0, len(c.UserAccesses)-1)
		for _, id := range c.UserAccesses {
			if id != userID {
				filtered = append(filtered, id)
			}
		}
		c.UserAccesses = filtered
		if err := s.write(tx, c); err != nil {
			return err
		}
	}
	return nil
}

// RemoveTeamAccess prunes a deleted team from every stored Git credential's
// access list without bumping Version or invalidating linked deployments.
func (s *Store) RemoveTeamAccess(tx portainer.Transaction, teamID portainer.TeamID) error {
	if teamID <= 0 {
		return nil
	}
	if err := tx.SetServiceName(bucket); err != nil {
		return err
	}
	list, err := s.List(tx)
	if err != nil {
		return err
	}
	for i := range list {
		c := &list[i]
		if !slices.Contains(c.TeamAccesses, teamID) {
			continue
		}
		filtered := make([]portainer.TeamID, 0, len(c.TeamAccesses)-1)
		for _, id := range c.TeamAccesses {
			if id != teamID {
				filtered = append(filtered, id)
			}
		}
		c.TeamAccesses = filtered
		if err := s.write(tx, c); err != nil {
			return err
		}
	}
	return nil
}
