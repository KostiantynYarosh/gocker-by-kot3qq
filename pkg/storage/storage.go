// Package storage provides a persistent key-value store backed by bbolt.
// All wingocker state (containers, images, networks, volumes) is stored here.
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Bucket names — each represents a top-level namespace in the database.
var (
	BucketContainers = []byte("containers")
	BucketImages     = []byte("images")
	BucketNetworks   = []byte("networks")
	BucketVolumes    = []byte("volumes")
	BucketMeta       = []byte("meta")
)

// ErrNotFound is returned when a key does not exist in the store.
var ErrNotFound = errors.New("storage: not found")

// Store wraps a bbolt database and exposes typed get/put/delete/list operations.
type Store struct {
	db *bolt.DB
}

// Open opens (or creates) the bbolt database at path and initialises all buckets.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: 3 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("storage: open %s: %w", path, err)
	}

	// Ensure all top-level buckets exist.
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{
			BucketContainers,
			BucketImages,
			BucketNetworks,
			BucketVolumes,
			BucketMeta,
		} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return fmt.Errorf("create bucket %s: %w", b, err)
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}

	return &Store{db: db}, nil
}

// Close closes the underlying database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Put serialises v as JSON and stores it under key in bucket.
func (s *Store) Put(bucket []byte, key string, v interface{}) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("storage: marshal %s/%s: %w", bucket, key, err)
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte(key), data)
	})
}

// Get retrieves the value stored under key in bucket and deserialises it into v.
// Returns ErrNotFound if the key does not exist.
func (s *Store) Get(bucket []byte, key string, v interface{}) error {
	return s.db.View(func(tx *bolt.Tx) error {
		data := tx.Bucket(bucket).Get([]byte(key))
		if data == nil {
			return ErrNotFound
		}
		return json.Unmarshal(data, v)
	})
}

// Delete removes key from bucket. It is a no-op if the key does not exist.
func (s *Store) Delete(bucket []byte, key string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Delete([]byte(key))
	})
}

// List retrieves all values from bucket and deserialises each into a new element
// produced by newFn. Returns a slice of interface{} — callers should type-assert.
func (s *Store) List(bucket []byte, newFn func() interface{}) ([]interface{}, error) {
	var results []interface{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).ForEach(func(_, v []byte) error {
			item := newFn()
			if err := json.Unmarshal(v, item); err != nil {
				return err
			}
			results = append(results, item)
			return nil
		})
	})
	return results, err
}

// Exists returns true if key exists in bucket.
func (s *Store) Exists(bucket []byte, key string) (bool, error) {
	var found bool
	err := s.db.View(func(tx *bolt.Tx) error {
		found = tx.Bucket(bucket).Get([]byte(key)) != nil
		return nil
	})
	return found, err
}

// PutMeta stores a string value under a metadata key (e.g. daemon version, schema version).
func (s *Store) PutMeta(key, value string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(BucketMeta).Put([]byte(key), []byte(value))
	})
}

// GetMeta retrieves a metadata string. Returns "" if not set.
func (s *Store) GetMeta(key string) (string, error) {
	var value string
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(BucketMeta).Get([]byte(key))
		if v != nil {
			value = string(v)
		}
		return nil
	})
	return value, err
}
