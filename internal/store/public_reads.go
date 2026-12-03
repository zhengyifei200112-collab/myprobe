package store

import (
	"database/sql"
	"net/url"
	"path/filepath"
)

// Dashboard metadata must not queue behind concurrent writes or long history
// queries. One read-only connection keeps a small page cache and never maps DB
// pages; the existing history reader and writer limits remain unchanged.
func openPublicReadDB(path string) (*sql.DB, error) {
	if path == ":memory:" {
		return nil, nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := "file:" + url.PathEscape(filepath.ToSlash(absolute)) +
		"?mode=ro&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=query_only(1)&_pragma=mmap_size(0)&_pragma=cache_size(-2048)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func (s *Store) publicQueryDB() *sql.DB {
	if s.publicDB != nil {
		return s.publicDB
	}
	// Keep shared in-memory Stores and single-DB diagnostic fixtures intact.
	return s.db
}
