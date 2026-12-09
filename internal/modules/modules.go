package modules

import (
	"database/sql"
	"errors"
	"sync/atomic"
)

const (
	webServerKey = "web_server_enabled"
	dockerKey    = "docker_enabled"
)

var (
	webServerEnabled atomic.Bool
	dockerEnabled    atomic.Bool
)

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) Load(installed bool) error {
	webServerErr := s.load(webServerKey, installed, &webServerEnabled)
	dockerErr := s.load(dockerKey, installed, &dockerEnabled)
	return errors.Join(webServerErr, dockerErr)
}

func (s *Store) SetWebServer(enabled bool) error {
	return s.set(webServerKey, enabled, &webServerEnabled)
}

func (s *Store) SetDocker(enabled bool) error {
	return s.set(dockerKey, enabled, &dockerEnabled)
}

func WebServerEnabled() bool {
	return webServerEnabled.Load()
}

func DockerEnabled() bool {
	return dockerEnabled.Load()
}

func (s *Store) load(key string, installed bool, flag *atomic.Bool) error {
	var value string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		flag.Store(installed)
		return nil
	}
	if err != nil {
		flag.Store(installed)
		return err
	}
	flag.Store(value == "1")
	return nil
}

func (s *Store) set(key string, enabled bool, flag *atomic.Bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	_, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return err
	}
	flag.Store(enabled)
	return nil
}
