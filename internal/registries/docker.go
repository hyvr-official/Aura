package registries

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"aura/internal/modules"
)

const (
	loginTimeout    = 60 * time.Second
	refreshInterval = 6 * time.Hour
)

var ErrDockerMissing = errors.New("Docker is not installed.")

func (r Registry) LoginServer() string {
	host, _, _ := strings.Cut(r.URL, "/")
	return strings.ToLower(host)
}

func Login(ctx context.Context, r Registry) error {
	if r.IsPublic() {
		return nil
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		return ErrDockerMissing
	}
	username, password := r.Username, r.Password
	if r.IsAmazonECR() {
		token, err := ecrPassword(ctx, r)
		if err != nil {
			return err
		}
		username, password = "AWS", token
	}
	cmd := exec.CommandContext(ctx, docker, "login", "--username", username, "--password-stdin", r.LoginServer())
	cmd.Stdin = strings.NewReader(password)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker login %s: %v: %s", r.LoginServer(), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func Logout(ctx context.Context, server string) error {
	docker, err := exec.LookPath("docker")
	if err != nil {
		return ErrDockerMissing
	}
	out, err := exec.CommandContext(ctx, docker, "logout", server).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker logout %s: %v: %s", server, err, strings.TrimSpace(string(out)))
	}
	return nil
}

type Authenticator struct {
	store *Store
	mu    sync.Mutex
}

func NewAuthenticator(store *Store) *Authenticator {
	return &Authenticator{store: store}
}

func (a *Authenticator) Start() {
	go func() {
		a.refresh(false)
		ticker := time.NewTicker(refreshInterval)
		defer ticker.Stop()
		for range ticker.C {
			a.refresh(true)
		}
	}()
}

func (a *Authenticator) Apply(previous, current *Registry) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
	defer cancel()

	if previous != nil && !previous.IsPublic() {
		if current == nil || current.IsPublic() || current.LoginServer() != previous.LoginServer() {
			a.release(ctx, previous.LoginServer(), previous.ID)
		}
	}
	if current == nil || current.IsPublic() {
		return nil
	}
	return Login(ctx, *current)
}

func (a *Authenticator) release(ctx context.Context, server string, excludeID int64) {
	list, err := a.store.List()
	if err != nil {
		log.Printf("list registries for %s: %v", server, err)
		return
	}
	for _, r := range list {
		if r.ID == excludeID || r.IsPublic() || r.LoginServer() != server {
			continue
		}
		if err := Login(ctx, r); err != nil {
			log.Printf("registry %q login: %v", r.Name, err)
		}
		return
	}
	if err := Logout(ctx, server); err != nil {
		log.Printf("registry logout: %v", err)
	}
}

func (a *Authenticator) refresh(ecrOnly bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !modules.DockerEnabled() {
		return
	}
	list, err := a.store.List()
	if err != nil {
		log.Printf("list registries: %v", err)
		return
	}
	done := map[string]bool{}
	for _, r := range list {
		if r.IsPublic() || done[r.LoginServer()] {
			continue
		}
		done[r.LoginServer()] = true
		if ecrOnly && !r.IsAmazonECR() {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
		err := Login(ctx, r)
		cancel()
		if errors.Is(err, ErrDockerMissing) {
			return
		}
		if err != nil {
			log.Printf("registry %q login: %v", r.Name, err)
		}
	}
}
